//go:build windows

package main

import (
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var user32 = syscall.NewLazyDLL("user32.dll")
var shell32 = syscall.NewLazyDLL("shell32.dll")
var kernel32 = syscall.NewLazyDLL("kernel32.dll")

func win(name string, args ...uintptr) uintptr {
	r, _, _ := user32.NewProc(name).Call(args...)
	return r
}
func utf(s string) uintptr { p, _ := syscall.UTF16PtrFromString(s); return uintptr(unsafe.Pointer(p)) }

type wndClass struct {
	Size, Style                                                uint32
	Proc                                                       uintptr
	ClsExtra, WndExtra                                         int32
	Instance, Icon, Cursor, Background, Menu, Class, SmallIcon uintptr
}
type notifyIcon struct {
	Size                uint32
	Wnd                 uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Timeout             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	Balloon             uintptr
}
type point struct{ X, Y int32 }
type msg struct {
	Wnd            uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Pt             point
	Private        uint32
}

var trayWindow atomic.Uintptr

func stopTray() {
	if h := trayWindow.Load(); h != 0 {
		win("PostMessageW", h, 0x10, 0, 0)
	}
}
func startTray(a *app) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const trayMsg = 0x8001
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	name, _ := syscall.UTF16PtrFromString("LegacyCCTVBridgeTray")
	icon := win("LoadIconW", instance, 1)
	if icon == 0 {
		icon = win("LoadIconW", 0, 32512)
	}
	var n notifyIcon
	notify := shell32.NewProc("Shell_NotifyIconW")
	taskbar := win("RegisterWindowMessageW", utf("TaskbarCreated"))
	cb := syscall.NewCallback(func(hwnd uintptr, m uint32, w, l uintptr) uintptr {
		switch {
		case uintptr(m) == taskbar:
			notify.Call(0, uintptr(unsafe.Pointer(&n)))
			return 0
		case m == trayMsg:
			switch uint32(l) {
			case 0x203:
				go a.openUI()
			case 0x205, 0x7b:
				menu := win("CreatePopupMenu")
				win("AppendMenuW",menu,0x0001,0,utf("HealthyDVR "+version+" TEST"))
				win("AppendMenuW",menu,0x0800,0,0)
				win("AppendMenuW", menu, 0, 1, utf("Открыть программу"))
				win("AppendMenuW", menu, 0, 2, utf("Завершить программу"))
				var p point
				win("GetCursorPos", uintptr(unsafe.Pointer(&p)))
				win("SetForegroundWindow", hwnd)
				cmd := win("TrackPopupMenu", menu, 0x100|2, uintptr(p.X), uintptr(p.Y), 0, hwnd, 0)
				win("DestroyMenu", menu)
				if cmd == 1 {
					go a.openUI()
				} else if cmd == 2 {
					go a.shutdown()
				}
			}
			return 0
		case m == 2:
			notify.Call(2, uintptr(unsafe.Pointer(&n)))
			win("PostQuitMessage", 0)
			return 0
		}
		return win("DefWindowProcW", hwnd, uintptr(m), w, l)
	})
	wc := wndClass{Size: uint32(unsafe.Sizeof(wndClass{})), Proc: cb, Instance: instance, Icon: icon, Class: uintptr(unsafe.Pointer(name))}
	if win("RegisterClassExW", uintptr(unsafe.Pointer(&wc))) == 0 {
		return
	}
	hwnd := win("CreateWindowExW", 0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return
	}
	trayWindow.Store(hwnd)
	defer trayWindow.Store(0)
	n = notifyIcon{Size: uint32(unsafe.Sizeof(notifyIcon{})), Wnd: hwnd, ID: 1, Flags: 7, Callback: trayMsg, Icon: icon}
	copy(n.Tip[:], syscall.StringToUTF16("HealthyDVR "+version+" TEST"))
	notify.Call(0, uintptr(unsafe.Pointer(&n)))
	var m msg
	for {
		r := win("GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		win("TranslateMessage", uintptr(unsafe.Pointer(&m)))
		win("DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
}
