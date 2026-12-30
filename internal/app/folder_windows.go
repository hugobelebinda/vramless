package app

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The parts of Windows' file dialog (IFileOpenDialog) that choosing a folder
// takes: the places of the methods in the COM tables, and the option flags.
const (
	comRelease        = 2
	dialogShow        = 3
	dialogSetOptions  = 9
	dialogGetOptions  = 10
	dialogSetTitle    = 17
	dialogGetResult   = 20
	itemGetName       = 5
	optionPickFolders = 0x20
	optionFilesOnDisk = 0x40
	nameFilePath      = 0x80058000
	resultCancelled   = 0x800704C7
)

var (
	classFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	ifaceFileOpenDialog = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	procCoCreate        = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	procForeground      = windows.NewLazySystemDLL("user32.dll").NewProc("GetForegroundWindow")
)

// comObject is a COM object: a pointer to its table of methods.
type comObject struct{ table *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.table[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 { //nolint:gosec // G115: an HRESULT is 32 bits
		return syscall.Errno(uint32(r)) //nolint:gosec // G115: as above
	}
	return nil
}

// pickFolder opens Windows' folder dialog over the app's window and
// returns the folder, or "" when the person cancelled.
func pickFolder(context.Context) (string, error) {
	runtime.LockOSThread() // COM belongs to the thread
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err != nil && !errors.Is(err, syscall.Errno(1)) {
		return "", fmt.Errorf("open the folder dialog: %w", err)
	}
	defer windows.CoUninitialize()
	var dialog *comObject
	r, _, _ := procCoCreate.Call(uintptr(unsafe.Pointer(&classFileOpenDialog)), 0, 1, uintptr(unsafe.Pointer(&ifaceFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if r != 0 || dialog == nil {
		return "", fmt.Errorf("open the folder dialog: %w", syscall.Errno(r))
	}
	defer func() { _ = dialog.call(comRelease) }()
	var options uint32
	if err := dialog.call(dialogGetOptions, uintptr(unsafe.Pointer(&options))); err != nil {
		return "", fmt.Errorf("open the folder dialog: %w", err)
	}
	if err := dialog.call(dialogSetOptions, uintptr(options|optionPickFolders|optionFilesOnDisk)); err != nil {
		return "", fmt.Errorf("open the folder dialog: %w", err)
	}
	if title, err := windows.UTF16PtrFromString("Add a project"); err == nil {
		_ = dialog.call(dialogSetTitle, uintptr(unsafe.Pointer(title)))
	}
	owner, _, _ := procForeground.Call() // the window that was just clicked
	if err := dialog.call(dialogShow, owner); err != nil {
		if errors.Is(err, syscall.Errno(resultCancelled)) {
			return "", nil
		}
		return "", fmt.Errorf("the folder dialog: %w", err)
	}
	var item *comObject
	if err := dialog.call(dialogGetResult, uintptr(unsafe.Pointer(&item))); err != nil {
		return "", fmt.Errorf("the folder dialog: %w", err)
	}
	defer func() { _ = item.call(comRelease) }()
	var name *uint16
	if err := item.call(itemGetName, nameFilePath, uintptr(unsafe.Pointer(&name))); err != nil {
		return "", fmt.Errorf("the folder dialog: %w", err)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name), nil
}
