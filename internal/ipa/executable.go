package ipa

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"os"
)

const (
	cpuARM64          = 0x0100000c
	maxExecutableRead = 64 << 20
)

// A stored file can be inspected with small random reads. For DEFLATE, bound
// expansion, including any skip to the end of a very large executable.
type executableReader struct {
	direct io.ReaderAt
	stream io.Reader
	pos    uint64
}

func (r *executableReader) read(off uint64, b []byte) bool {
	if r.direct != nil {
		return readAt(r.direct, b, int64(off)) == nil
	}
	if off < r.pos || off+uint64(len(b)) > maxExecutableRead {
		return false
	}
	if _, err := io.CopyN(io.Discard, r.stream, int64(off-r.pos)); err != nil {
		return false
	}
	if _, err := io.ReadFull(r.stream, b); err != nil {
		return false
	}
	r.pos = off + uint64(len(b))
	return true
}

func (i *Info) checkExecutable(f *zip.File, ipa *os.File) {
	var r executableReader
	if f.Method == zip.Store && f.UncompressedSize64 > maxExecutableRead {
		off, err := f.DataOffset()
		if err != nil || off < 0 || off > i.Size || f.UncompressedSize64 > uint64(i.Size-off) {
			i.problem("主应用可执行文件位置无效。")
			return
		}
		r.direct = io.NewSectionReader(ipa, off, int64(f.UncompressedSize64))
	} else {
		stream, err := f.Open()
		if err != nil {
			i.problem("主应用可执行文件读取失败。")
			return
		}
		defer stream.Close()
		r.stream = stream
	}
	if !i.checkMachO(&r, f.UncompressedSize64) {
		i.problem("主应用不是有效的 iOS arm64 可执行文件，或签名结构损坏，请重新导出真机发布包。")
		return
	}
	if f.UncompressedSize64 <= maxExecutableRead {
		// Reading to EOF also checks archive/zip's size and CRC, including
		// when the last header read returned both bytes and a checksum error.
		if _, err := io.Copy(io.Discard, r.stream); err != nil {
			i.problem("主应用可执行文件损坏或 CRC 校验失败。")
		}
	}
}

// Inspect the main arm64 slice. A universal binary may have additional
// slices; validate all their ranges before selecting the first arm64 slice.
func (i *Info) checkMachO(r *executableReader, size uint64) bool {
	var head [32]byte
	if size < 32 || !r.read(0, head[:8]) {
		return false
	}
	le, be := binary.LittleEndian, binary.BigEndian
	var base uint64
	switch be.Uint32(head[:]) {
	case 0xcafebabe, 0xcafebabf:
		n := be.Uint32(head[4:])
		width := 20
		if be.Uint32(head[:]) == 0xcafebabf {
			width = 32
		}
		if n == 0 || n > 32 {
			return false
		}
		entries := make([]byte, int(n)*width)
		if !r.read(8, entries) {
			return false
		}
		var selected uint64
		var slices [][2]uint64
		for len(entries) > 0 {
			off, length := uint64(be.Uint32(entries[8:])), uint64(be.Uint32(entries[12:]))
			if width == 32 {
				off, length = be.Uint64(entries[8:]), be.Uint64(entries[16:])
			}
			if off < 8+uint64(n)*uint64(width) || off > size || length < 32 || length > size-off {
				return false
			}
			for _, other := range slices {
				if off < other[1] && other[0] < off+length {
					return false
				}
			}
			slices = append(slices, [2]uint64{off, off + length})
			if be.Uint32(entries) == cpuARM64 && (base == 0 || off < base) {
				base, selected = off, length
			}
			entries = entries[width:]
		}
		if base == 0 {
			return false
		}
		if r.direct == nil && base+32 > maxExecutableRead {
			i.warn("多架构主程序的 arm64 切片超出预检读取上限，仅核对了切片边界。")
			return true
		}
		size = selected
		if !r.read(base, head[:8]) {
			return false
		}
		if n > 1 {
			i.warn("多架构主程序仅预检了首个 arm64 切片的签名结构。")
		}
	}
	if !r.read(base+8, head[8:]) || le.Uint32(head[:]) != 0xfeedfacf ||
		le.Uint32(head[4:]) != cpuARM64 || le.Uint32(head[12:]) != 2 { // MH_EXECUTE
		return false
	}
	n, length := le.Uint32(head[16:]), le.Uint32(head[20:])
	if n == 0 || length > 4<<20 || n > length/8 || uint64(length) > size-32 {
		return false
	}
	if r.direct == nil && base+32+uint64(length) > maxExecutableRead {
		i.warn("多架构主程序的加载命令超出预检读取上限，仅核对了 arm64 文件头和切片边界。")
		return true
	}
	commands := make([]byte, length)
	if !r.read(base+32, commands) {
		return false
	}
	var offset, signatureSize uint64
	for range n {
		if len(commands) < 8 {
			return false
		}
		cmd, s := le.Uint32(commands), le.Uint32(commands[4:])
		if s < 8 || s%8 != 0 || s > uint32(len(commands)) {
			return false
		}
		switch cmd {
		case 0x32: // LC_BUILD_VERSION
			if s < 24 || le.Uint32(commands[8:]) != 2 { // PLATFORM_IOS
				return false
			}
		case 0x24, 0x2f, 0x30: // legacy macOS, tvOS, watchOS minimum versions
			return false
		case 0x1d: // LC_CODE_SIGNATURE
			if s != 16 || offset != 0 {
				return false
			}
			offset, signatureSize = uint64(le.Uint32(commands[8:])), uint64(le.Uint32(commands[12:]))
			if offset < uint64(length)+32 || signatureSize < 64 || offset+signatureSize > size {
				return false
			}
		}
		commands = commands[s:]
	}
	if len(commands) != 0 || offset == 0 {
		return false
	}
	if r.direct == nil && base+offset+signatureSize > maxExecutableRead {
		i.warn("压缩主程序较大，已检查签名命令和范围，未展开末尾的签名内容。")
		return true
	}
	return validSignature(r, base+offset, signatureSize)
}

// Validate the embedded SuperBlob and its primary CodeDirectory, without
// verifying the certificate chain, cryptographic signature or code hashes.
func validSignature(r *executableReader, off, length uint64) bool {
	var header [12]byte
	be := binary.BigEndian
	if !r.read(off, header[:]) || be.Uint32(header[:]) != 0xfade0cc0 {
		return false
	}
	total, count := uint64(be.Uint32(header[4:])), uint64(be.Uint32(header[8:]))
	if count == 0 || count > 256 || total > length || total < 12+count*8 {
		return false
	}
	index := make([]byte, count*8)
	if !r.read(off+12, index) {
		return false
	}
	var primary uint64
	for len(index) > 0 {
		pos := uint64(be.Uint32(index[4:]))
		if pos < 12+count*8 || pos+8 > total {
			return false
		}
		if be.Uint32(index) == 0 {
			if primary != 0 {
				return false
			}
			primary = pos
		}
		index = index[8:]
	}
	if primary == 0 || primary+44 > total || !r.read(off+primary, header[:8]) {
		return false
	}
	size := uint64(be.Uint32(header[4:]))
	return be.Uint32(header[:]) == 0xfade0c02 && size >= 44 && size <= total-primary
}
