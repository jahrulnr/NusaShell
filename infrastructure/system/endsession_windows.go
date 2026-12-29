//go:build windows

package system

import (
	"log/slog"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wsPopup           = 0x80000000
)

// endSessionHook is the callback WatchEndSession installs; the window
// proc reads it on the window's own thread. endSessionDone closes when
// the drain it started has finished — the query handler waits on it
// before consenting, which is the time Windows gives an app to save.
var (
	endSessionHook func()
	endSessionDone <-chan struct{}
)

// endSessionConsentWait caps how long the query handler holds consent
// open for the drain. It is deliberately below the drain's own budget:
// whatever has not finished by then dies with the process either way,
// and a longer stall only delays the session's teardown.
const endSessionConsentWait = 10 * time.Second

var (
	registerClassEx = windows.NewLazySystemDLL("user32.dll").NewProc("RegisterClassExW")
	createWindowEx  = windows.NewLazySystemDLL("user32.dll").NewProc("CreateWindowExW")
	getMessage      = windows.NewLazySystemDLL("user32.dll").NewProc("GetMessageW")
	translateMsg    = windows.NewLazySystemDLL("user32.dll").NewProc("TranslateMessage")
	dispatchMsg     = windows.NewLazySystemDLL("user32.dll").NewProc("DispatchMessageW")
	defWindowProc   = windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
	getModuleHandle = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

// wndClassEx mirrors WNDCLASSEXW — user32 has no binding in x/sys.
type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

// winMsg mirrors MSG.
type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

func endSessionWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmQueryEndSession:
		// Consent — but only after the drain has had its window. Windows
		// freezes this process's threads as soon as WM_ENDSESSION lands,
		// and ENDSESSION follows QUERY almost at once, so the sequence
		// must already be running — and given time — before we answer.
		// Blocking this proc is safe: it is the window's own thread, and
		// the session manager expects apps to take time here.
		slog.Info("session end query received")
		if endSessionHook != nil {
			endSessionHook()
		}
		if endSessionDone != nil {
			select {
			case <-endSessionDone:
			case <-time.After(endSessionConsentWait):
				slog.Warn("session end drain still running at consent deadline")
			}
		}
		return 1
	case wmEndSession:
		slog.Info("session end broadcast received", "ending", wParam != 0)
		if wParam != 0 && endSessionHook != nil {
			endSessionHook()
		}
		return 0
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}

// WatchEndSession calls onEnd when Windows begins ending the session —
// logoff or shutdown. The server is console-less, so it keeps one hidden
// window purely to hear the broadcast; done closes when the drain onEnd
// started has finished, and the query handler holds consent open until
// then or endSessionConsentWait passes. The process gets no console
// control event for this, which is why a window is the only channel left.
//
// The window and its message pump live on one dedicated thread: a window
// belongs to the thread that created it, and only that thread's GetMessage
// retrieves its messages.
func WatchEndSession(onEnd func(), done <-chan struct{}) {
	endSessionHook = onEnd
	endSessionDone = done
	go watchEndSession()
}

func watchEndSession() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	className, err := windows.UTF16PtrFromString("NusaShellEndSession")
	if err != nil {
		return
	}
	wc := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   syscall.NewCallback(endSessionWndProc),
		ClassName: className,
	}
	if inst, _, _ := getModuleHandle.Call(0); inst != 0 {
		wc.Instance = inst
	}
	atom, _, lerr := registerClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	// ERROR_CLASS_ALREADY_EXISTS: a second watch in this process reuses
	// the first registration — the window below still gets created.
	if atom == 0 && lerr != syscall.Errno(1410) {
		slog.Warn("session-end watch: window class registration failed", "err", lerr)
		return
	}
	if hwnd, _, _ := createWindowEx.Call(0, uintptr(unsafe.Pointer(className)), 0, wsPopup,
		0, 0, 1, 1, 0, 0, wc.Instance, 0); hwnd == 0 {
		slog.Warn("session-end watch: window creation failed")
		return
	}
	slog.Info("session-end watch armed")
	for {
		var m winMsg
		ret, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		translateMsg.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}
