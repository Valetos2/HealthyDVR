//go:build windows

package main

import (
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

// Local dependency smoke check, no device connection or credentials.
func hikCheck(root string) int {
	dir := filepath.Join(root, "sdk")
	if !filepath.IsAbs(dir) || len(dir) > 240 {
		return 2
	}
	path, e := syscall.UTF16PtrFromString(dir)
	if e != nil {
		return 2
	}
	v, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("SetDllDirectoryW").Call(uintptr(unsafe.Pointer(path)))
	runtime.KeepAlive(path)
	if v == 0 {
		return 2
	}
	for dll, names := range map[string][]string{
		"HCNetSDK.dll": {"NET_DVR_Init", "NET_DVR_Cleanup", "NET_DVR_GetLastError", "NET_DVR_GetSDKVersion", "NET_DVR_SetConnectTime", "NET_DVR_SetReconnect", "NET_DVR_Login_V30", "NET_DVR_Logout", "NET_DVR_SetSDKSecretKey", "NET_DVR_RealPlay_V40", "NET_DVR_StopRealPlay", "NET_DVR_SetSDKInitCfg", "NET_DVR_PlayBackByTime_V40", "NET_DVR_SetPlayDataCallBack_V40", "NET_DVR_PlayBackControl_V40", "NET_DVR_StopPlayBack"},
		"PlayCtrl.dll": {"PlayM4_GetPort", "PlayM4_FreePort", "PlayM4_SetSecretKey", "PlayM4_SetStreamOpenMode", "PlayM4_OpenStream", "PlayM4_SetDecCallBack", "PlayM4_Play", "PlayM4_InputData", "PlayM4_GetLastError", "PlayM4_Stop", "PlayM4_CloseStream", "PlayM4_GetSourceBufferRemain"},
	} {
		d := syscall.NewLazyDLL(filepath.Join(dir, dll))
		if d.Load() != nil {
			return 3
		}
		for _, name := range names {
			if d.NewProc(name).Find() != nil {
				return 4
			}
		}
	}
	return 0
}
