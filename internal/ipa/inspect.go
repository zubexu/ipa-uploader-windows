// Package ipa performs a read-only, structural preflight of the main iOS app.
// It does not verify cryptographic signatures, revocation or App Store rules.
package ipa

import (
	"archive/zip"
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"howett.net/plist"
	"shipipa/internal/desktop"
)

type Info struct {
	BundleID string   `json:"bundleId"`
	Version  string   `json:"version"`
	Build    string   `json:"build"`
	Name     string   `json:"name"`
	Team     string   `json:"team"`
	Profile  string   `json:"profile"`
	Expires  string   `json:"expires"`
	Size     int64    `json:"size"`
	IconPNG  string   `json:"iconPng,omitempty"`
	Problems []string `json:"problems"`
	Warnings []string `json:"warnings"`
}

type appInfo struct {
	ID              string    `plist:"CFBundleIdentifier"`
	Version         string    `plist:"CFBundleShortVersionString"`
	Build           string    `plist:"CFBundleVersion"`
	Display         string    `plist:"CFBundleDisplayName"`
	Name            string    `plist:"CFBundleName"`
	Executable      string    `plist:"CFBundleExecutable"`
	Platform        string    `plist:"DTPlatformName"`
	Icons           iconGroup `plist:"CFBundleIcons"`
	IPadIcons       iconGroup `plist:"CFBundleIcons~ipad"`
	LegacyIconFiles []string  `plist:"CFBundleIconFiles"`
	LegacyIcon      string    `plist:"CFBundleIconFile"`
}

// Inspect does not close f or move its seek position. An error indicates an
// unreadable package. Problems are blockers even if the error is nil.
func Inspect(f *os.File) (Info, error) {
	i := Info{Problems: []string{}, Warnings: []string{}, Profile: "未确定"}
	stat, err := f.Stat()
	if err != nil || !desktop.RegularFile(f, stat) {
		return i, errors.New("无法读取 IPA 文件，请检查文件权限。")
	}
	i.Size = stat.Size()
	zr, err := openArchive(f, i.Size)
	if err != nil {
		return i, err
	}
	find := zr.find
	var app appInfo
	if !decode(readMeta(find("Info.plist")), &app) {
		return i, errors.New("主应用的 Info.plist 无法解析、已损坏或超过大小限制。")
	}
	if len(app.ID) > 255 || len(app.Version) > 64 || len(app.Build) > 64 || !safeText(app.Display, 1024) || !safeText(app.Name, 1024) {
		return i, errors.New("主应用信息过长或包含无效字符，请重新导出 IPA。")
	}
	i.BundleID, i.Version, i.Build = app.ID, app.Version, app.Build
	i.IconPNG = zr.appIcon(app)
	i.Name = app.Display
	if i.Name == "" {
		i.Name = app.Name
	}
	if i.Name == "" {
		i.Name = app.ID
	}
	if !bundleFormat.MatchString(app.ID) {
		i.problem("Info.plist 的应用包名缺失或无效（CFBundleIdentifier）。")
	}
	if !releaseFormat.MatchString(app.Version) {
		i.problem("Info.plist 的版本号缺失或无效（CFBundleShortVersionString）。")
	}
	if !buildFormat.MatchString(app.Build) {
		i.problem("Info.plist 的构建号缺失或无效（CFBundleVersion）。")
	}
	if app.Platform != "" && !strings.EqualFold(app.Platform, "iphoneos") {
		i.problem("当前 IPA 不是 iOS 真机构建，请重新导出 App Store 发布包。")
	}
	if !validResources(find("_CodeSignature/CodeResources")) {
		i.problem("主应用缺少有效的 _CodeSignature/CodeResources 签名资源，或文件损坏、超过预检上限。")
	}
	if app.Executable == "" || !safeText(app.Executable, 1024) || strings.ContainsAny(app.Executable, "/\\:") ||
		app.Executable == "." || app.Executable == ".." {
		i.problem("主应用 CFBundleExecutable 无效。")
	} else if exe := find(app.Executable); exe == nil || exe.UncompressedSize64 == 0 {
		i.problem("主应用缺少可执行文件。")
	} else {
		i.checkExecutable(exe, f)
	}
	const profileName = "embedded.mobileprovision"
	if zr.files[zr.root+profileName] == nil {
		i.warn("未包含 embedded.mobileprovision，无法核对分发类型、包名授权及有效期。请确认使用正确的 App Store 导出包。")
	} else if data := readMeta(find(profileName)); data == nil {
		i.problem("无法读取嵌入的描述文件，文件损坏或超过大小限制。")
	} else {
		i.checkProfile(data, time.Now())
	}
	return i, nil
}

var (
	bundleFormat  = regexp.MustCompile(`^[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*$`)
	releaseFormat = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	buildFormat   = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}((d|a|b|fc)[0-9]+)?$`)
)

func safeText(s string, limit int) bool {
	if len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return false
		}
	}
	return true
}

func (i *Info) problem(s string) { i.Problems = append(i.Problems, s) }
func (i *Info) warn(s string)    { i.Warnings = append(i.Warnings, s) }

func readMeta(f *zip.File) []byte {
	const limit = maxMeta
	if f == nil || f.UncompressedSize64 == 0 || f.UncompressedSize64 > limit || f.CompressedSize64 > limit+(1<<20) {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(b) > limit {
		return nil
	}
	return b
}

func decode(b []byte, v any) (ok bool) {
	// Guard against invalid offsets in malformed binary plists.
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	if bytes.HasPrefix(b, []byte("bplist")) {
		if !boundedPlist(b) {
			return false
		}
	} else if !boundedXML(bytes.NewReader(b), false) {
		return false
	}
	format, err := plist.Unmarshal(b, v)
	return err == nil && (format == plist.XMLFormat || format == plist.BinaryFormat)
}

// The signature resource manifest can be much bigger than Info.plist.
// Stream XML without materializing per-resource dictionaries in memory.
func validResources(f *zip.File) bool {
	const limit = 96 << 20
	if f == nil || f.UncompressedSize64 == 0 || f.UncompressedSize64 > limit || f.CompressedSize64 > limit+(1<<20) {
		return false
	}
	r, err := f.Open()
	if err != nil {
		return false
	}
	defer r.Close()
	br := bufio.NewReader(io.LimitReader(r, limit+1))
	magic, err := br.Peek(6)
	if err != nil {
		return false
	}
	if string(magic) != "bplist" {
		return boundedXML(br, true)
	}
	if f.UncompressedSize64 > maxMeta {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(br, maxMeta+1))
	var manifest struct {
		Files  *struct{} `plist:"files"`
		Files2 *struct{} `plist:"files2"`
	}
	return err == nil && decode(b, &manifest) && (manifest.Files != nil || manifest.Files2 != nil)
}
