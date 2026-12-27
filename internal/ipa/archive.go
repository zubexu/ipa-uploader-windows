package ipa

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"strings"
)

// Local safety limits, not App Store policy. Never allocate based on an
// untrusted ZIP64 count or expand the game assets to inspect an IPA.
const (
	maxArchive   = 16 << 30
	maxDirectory = 64 << 20
	maxEntries   = 250000
	maxExpanded  = 64 << 30
	maxName      = 4096
)

var (
	errZip    = errors.New("IPA 压缩包目录损坏或不完整，请重新导出。")
	errBudget = errors.New("IPA 文件、目录、条目数或解压总量超过本机安全预检上限。")
)

// archive/zip retains this ReaderAt for subsequent entry opens. Keep an
// independent compressed-input budget even after the directory is indexed.
type archiveIndex struct {
	io.ReaderAt
	remaining int64
	exceeded  bool
}

func (r *archiveIndex) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || int64(len(p)) > r.remaining {
		r.exceeded = true
		return 0, io.ErrShortBuffer
	}
	r.remaining -= int64(len(p))
	return r.ReaderAt.ReadAt(p, off)
}

// Check the size and count before zip.NewReader preallocates its []*File.
// Only single-disk, non-self-extracting ZIP/ZIP64 containers are valid IPAs.
func directory(r io.ReaderAt, size int64) (offset, count int64, err error) {
	if size < 22 {
		return 0, 0, errZip
	}
	if size > maxArchive {
		return 0, 0, errBudget
	}
	tail := make([]byte, min(size, 65<<10))
	if _, e := r.ReadAt(tail, size-int64(len(tail))); e != nil {
		return 0, 0, errZip
	}
	pos := bytes.LastIndex(tail[:len(tail)-18], []byte("PK\x05\x06"))
	if pos < 0 {
		return 0, 0, errZip
	}
	le := binary.LittleEndian
	end := tail[pos:]
	if 22+int(le.Uint16(end[20:])) != len(end) || le.Uint32(end[4:]) != 0 || le.Uint16(end[8:]) != le.Uint16(end[10:]) {
		return 0, 0, errZip
	}
	boundary := uint64(size) - uint64(len(end))
	n := uint64(le.Uint16(end[10:]))
	length := uint64(le.Uint32(end[12:]))
	start := uint64(le.Uint32(end[16:]))
	// Include the 0xffff directory-length sentinel checked by archive/zip.
	if n == 0xffff || length == 0xffff || length == 0xffffffff || start == 0xffffffff {
		var loc [20]byte
		if boundary < 20 || readAt(r, loc[:], int64(boundary)-20) != nil {
			return 0, 0, errZip
		}
		if le.Uint32(loc[:]) == 0x07064b50 {
			p := le.Uint64(loc[8:])
			var z [56]byte
			if le.Uint32(loc[4:]) != 0 || le.Uint32(loc[16:]) != 1 || boundary < 76 || p > boundary-76 ||
				readAt(r, z[:], int64(p)) != nil || le.Uint32(z[:]) != 0x06064b50 ||
				le.Uint64(z[4:]) != boundary-p-32 || le.Uint64(z[16:]) != 0 || le.Uint64(z[24:]) != le.Uint64(z[32:]) {
				return 0, 0, errZip
			}
			boundary = p
			n, length, start = le.Uint64(z[32:]), le.Uint64(z[40:]), le.Uint64(z[48:])
		}
	}
	if n > maxEntries || length > maxDirectory {
		return 0, 0, errBudget
	}
	if n == 0 || start > boundary || boundary-start != length || n > length/46 {
		return 0, 0, errZip
	}
	// The standard reader checks the final count modulo 65536. Scan the
	// fixed headers first so a smaller declared count cannot bypass the cap.
	br := bufio.NewReaderSize(io.NewSectionReader(r, int64(start), int64(length)), 64<<10)
	var hdr [46]byte
	for range n {
		if _, e := io.ReadFull(br, hdr[:]); e != nil || le.Uint32(hdr[:]) != 0x02014b50 || le.Uint16(hdr[34:]) != 0 {
			return 0, 0, errZip
		}
		name := int(le.Uint16(hdr[28:]))
		if name < 1 || name > maxName {
			return 0, 0, errZip
		}
		if _, e := br.Discard(name + int(le.Uint16(hdr[30:])) + int(le.Uint16(hdr[32:]))); e != nil {
			return 0, 0, errZip
		}
	}
	if _, e := br.ReadByte(); e != io.EOF {
		return 0, 0, errZip
	}
	return int64(start), int64(n), nil
}

func readAt(r io.ReaderAt, b []byte, off int64) error {
	n, err := r.ReadAt(b, off)
	if err == nil && n != len(b) {
		return io.ErrUnexpectedEOF
	}
	return err
}

type archive struct {
	root           string
	directoryStart int64
	files          map[string]*zip.File
}

func safeName(name string) bool {
	name = strings.TrimSuffix(name, "/")
	return len(name) <= maxName && name != "." && fs.ValidPath(name) &&
		!strings.ContainsAny(name, "\\\x00\r\n") && !strings.ContainsRune(name, ':')
}

func openArchive(reader io.ReaderAt, size int64) (*archive, error) {
	start, count, err := directory(reader, size)
	if err != nil {
		return nil, err
	}
	index := archiveIndex{ReaderAt: reader, remaining: maxDirectory + (256 << 10)}
	zr, err := zip.NewReader(&index, size)
	if index.exceeded {
		return nil, errBudget
	}
	if err != nil || int64(len(zr.File)) != count {
		return nil, errZip
	}
	index.remaining = 256 << 20
	a := &archive{directoryStart: start, files: make(map[string]*zip.File, count)}
	var expanded, compressed uint64
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !safeName(f.Name) || a.files[name] != nil {
			return nil, errors.New("IPA 包含不安全的路径或重复条目，请重新导出。")
		}
		if f.Flags&0x41 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) {
			return nil, errors.New("不支持加密或使用非常规压缩算法的 IPA。")
		}
		if f.UncompressedSize64 > maxExpanded-expanded || f.CompressedSize64 > uint64(start)-compressed {
			return nil, errBudget
		}
		if (f.Method == zip.Store && f.UncompressedSize64 != f.CompressedSize64) ||
			(strings.HasSuffix(f.Name, "/") && f.UncompressedSize64 != 0) ||
			(f.UncompressedSize64 != 0 && f.CompressedSize64 == 0) {
			return nil, errZip
		}
		expanded += f.UncompressedSize64
		compressed += f.CompressedSize64
		a.files[name] = f
		dir, leaf, ok := strings.Cut(strings.TrimPrefix(name, "Payload/"), "/")
		if !ok || !strings.HasPrefix(name, "Payload/") || !strings.HasSuffix(dir, ".app") || !strings.EqualFold(leaf, "Info.plist") {
			continue
		}
		if a.root != "" || leaf != "Info.plist" || dir == ".app" {
			return nil, errors.New("IPA 中存在多个主应用或 Info.plist 名称有误，无法确定上传目标。")
		}
		a.root = "Payload/" + dir + "/"
	}
	if a.root == "" {
		return nil, errors.New("找不到 Payload 目录下主应用的 Info.plist。")
	}
	return a, nil
}

// Never extract or follow a link. Auxiliary assets can include links, but
// each object inspected below must be an ordinary, unambiguous ZIP member.
func (a *archive) find(name string) *zip.File {
	f := a.files[a.root+name]
	if f == nil || !f.Mode().IsRegular() {
		return nil
	}
	off, err := f.DataOffset()
	if err != nil || off < 0 || off > a.directoryStart || f.CompressedSize64 > uint64(a.directoryStart-off) {
		return nil
	}
	return f
}
