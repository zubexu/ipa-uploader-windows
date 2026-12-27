package asc

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Only identifiers, fingerprints, a confirmed byte boundary and finite states
// survive a process restart. Never serialize requests, URLs, responses or paths.
type receipt struct {
	Phase    string
	Upload   string
	File     string
	Digest   string
	NameHash string
	Plan     string
	Ack      int64
}
type journal struct {
	dir, key string
	record   receipt
}

var hex64 = regexp.MustCompile("^[a-f0-9]{64}$")

func fingerprint(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func runKey(a App, version, build string) string {
	return fingerprint("IOS\x00" + a.ID + "\x00" + version + "\x00" + build)
}
func (j journal) name() string { return filepath.Join(j.dir, j.key+".json") }

var badRecord = errors.New("本机接续记录无效。为避免重复上传，请在 App Store Connect 核实原任务后使用新的构建号。")

func (j *journal) load() error {
	if j.dir == "" {
		return errors.New("无法定位本机接续目录。请检查当前 Windows 用户的本地应用数据目录。")
	}
	info, e := os.Lstat(j.name())
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return badRecord
	}
	f, e := os.Open(j.name())
	if e != nil {
		return badRecord
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(b) > 4096 || json.Unmarshal(b, &j.record) != nil {
		return badRecord
	}
	r := j.record
	if !hex64.MatchString(r.Digest) || !hex64.MatchString(r.NameHash) || r.Ack < 0 || (r.Plan != "" && !hex64.MatchString(r.Plan)) || (r.Ack > 0 && r.Plan == "") {
		return badRecord
	}
	if r.Upload != "" && !idFormat.MatchString(r.Upload) || r.File != "" && !idFormat.MatchString(r.File) {
		return badRecord
	}
	switch r.Phase {
	case "creating", "rejected":
		if r.Upload != "" || r.File != "" || r.Plan != "" || r.Ack != 0 {
			return badRecord
		}
	case "reserved", "registering":
		if r.Upload == "" || r.File != "" || r.Ack != 0 || r.Plan != "" {
			return badRecord
		}
	case "transfer", "commit", "submitted", "done", "failed":
		if r.Upload == "" || r.File == "" || (r.Phase != "transfer" && r.Phase != "failed" && (r.Plan == "" || r.Ack == 0)) {
			return badRecord
		}
	default:
		return badRecord
	}
	return nil
}
func (j *journal) save(phase string) error {
	j.record.Phase = phase
	bad := errors.New("无法写入接续记录，已停止后续操作。请检查本地磁盘空间与权限，并先核对苹果端状态。")
	if j.dir == "" || os.MkdirAll(j.dir, 0700) != nil {
		return bad
	}
	f, e := os.CreateTemp(j.dir, ".upload-*")
	if e != nil {
		return bad
	}
	defer os.Remove(f.Name())
	if json.NewEncoder(f).Encode(j.record) != nil || f.Sync() != nil {
		f.Close()
		return bad
	}
	if f.Close() != nil || os.Rename(f.Name(), j.name()) != nil {
		return bad
	}
	return nil
}

// Hash in one pass with cancellation. MD5 is only for ASC's file checksum.
// SHA-256 binds local recovery to the exact IPA, independent of its location.
func hashes(ctx context.Context, f *os.File, size int64, notify Notify) (string, string, error) {
	check, identity := md5.New(), sha256.New()
	buf := make([]byte, 512*1024)
	var n int64
	next := time.Now().Add(400 * time.Millisecond)
	r := io.NewSectionReader(f, 0, size)
	for n < size {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		count, e := r.Read(buf)
		if count == 0 || e != nil && e != io.EOF {
			return "", "", errors.New("文件被截断或无法读取，请重新选择 IPA。")
		}
		if _, e = check.Write(buf[:count]); e != nil {
			return "", "", errors.New("当前系统无法生成上传所用的文件校验值。")
		}
		identity.Write(buf[:count])
		n += int64(count)
		if time.Now().After(next) {
			notify(Event{Phase: "hash", Message: fmt.Sprintf("校验本地文件 · %.0f%%", 100*float64(n)/float64(size))})
			next = time.Now().Add(400 * time.Millisecond)
		}
	}
	return fmt.Sprintf("%x", check.Sum(nil)), fmt.Sprintf("%x", identity.Sum(nil)), nil
}
func planHash(ops []operation) string {
	h := sha256.New()
	for _, op := range ops {
		fmt.Fprintf(h, "%d/%d/%d;", op.Offset, op.Length, op.PartNumber)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
