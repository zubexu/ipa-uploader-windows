package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32    = syscall.NewLazyDLL("kernel32.dll")
	driveType   = kernel32.NewProc("GetDriveTypeW")
	finalName   = kernel32.NewProc("GetFinalPathNameByHandleW")
	fileInfoEx  = kernel32.NewProc("GetFileInformationByHandleEx")
	createMutex = kernel32.NewProc("CreateMutexW")
)

func localDrive(path string) bool {
	if !windowsFileName(path) {
		return false
	}
	root, _ := syscall.UTF16PtrFromString(path[:3])
	t, _, _ := driveType.Call(uintptr(unsafe.Pointer(root)))
	// DRIVE_REMOVABLE, DRIVE_FIXED, DRIVE_CDROM, DRIVE_RAMDISK.
	return t == 2 || t == 3 || t == 5 || t == 6
}

func localFile(path string) bool {
	path = filepath.FromSlash(path)
	if !localDrive(path) {
		return false
	}
	// Check each component before accessing its children. This rejects
	// mapped drives and name-surrogate directories before opening a file.
	for i := 3; i <= len(path); i++ {
		if i != len(path) && path[i] != '\\' {
			continue
		}
		p, err := syscall.UTF16PtrFromString(`\\?\` + path[:i])
		if err != nil {
			return false
		}
		var data syscall.Win32finddata
		h, err := syscall.FindFirstFile(p, &data)
		if err != nil {
			return false
		}
		syscall.FindClose(h)
		if !windowsEntry(data.FileAttributes, data.Reserved0, i == len(path)) {
			return false
		}
	}
	return true
}

func openFile(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(`\\?\` + filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	// Deny concurrent writes and replacement while this particular file is
	// in use. OPEN_REPARSE_POINT avoids following a swapped leaf symlink.
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// RegularFile accepts ordinary files and resident Cloud Files. Go may mark a
// resident OneDrive file ModeIrregular solely because it has a reparse tag.
func RegularFile(f *os.File, st os.FileInfo) bool {
	if f == nil || st == nil {
		return false
	}
	data, ok := st.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false
	}
	if data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return st.Mode().IsRegular() && windowsEntry(data.FileAttributes, 0, true)
	}
	const fileAttributeTagInfo = 9
	var info struct{ Attributes, Tag uint32 }
	r, _, _ := fileInfoEx.Call(f.Fd(), fileAttributeTagInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	runtime.KeepAlive(f)
	return r != 0 && windowsEntry(info.Attributes, info.Tag, true)
}

func samePath(f *os.File, _ os.FileInfo, path string) bool {
	buf := make([]uint16, 32768)
	n, _, _ := finalName.Call(f.Fd(), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
	runtime.KeepAlive(f)
	if n == 0 || n >= uintptr(len(buf)) {
		return false
	}
	resolved, ok := strings.CutPrefix(syscall.UTF16ToString(buf[:n]), `\\?\`)
	if !ok || !localDrive(resolved) {
		return false
	}
	requested := filepath.FromSlash(path)
	if strings.EqualFold(resolved, requested) {
		return true
	}
	// TEMP and profile directories can contain 8.3 aliases. Only accept a
	// matching expansion of the requested path, never a different suffix.
	if !strings.Contains(requested, "~") || !strings.EqualFold(filepath.Ext(resolved), filepath.Ext(requested)) {
		return false
	}
	p, err := syscall.UTF16PtrFromString(`\\?\` + requested)
	if err != nil {
		return false
	}
	size, err := syscall.GetLongPathName(p, &buf[0], uint32(len(buf)))
	return err == nil && size > 0 && size < uint32(len(buf)) &&
		strings.EqualFold(syscall.UTF16ToString(buf[:size]), `\\?\`+resolved)
}

func lockTask(name string) (func(), error) {
	p, _ := syscall.UTF16PtrFromString(`Local\IPAUploader-` + name)
	// Use atomic creation of a non-inheritable kernel object as a lease.
	// No thread owns it. Go can therefore release it from a different OS
	// thread, and Windows closes the handle on abnormal process exit too.
	h, _, err := createMutex.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return nil, errors.New("无法锁定上传任务，请检查 Windows 权限后重试。")
	}
	closeHandle := func() { _ = syscall.CloseHandle(syscall.Handle(h)) }
	if err == syscall.ERROR_ALREADY_EXISTS {
		closeHandle()
		return nil, errLocked
	}
	return closeHandle, nil
}
