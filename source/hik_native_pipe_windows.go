//go:build windows
package main
import("errors";"os";"os/exec";"strconv";"syscall")
const nativeMediaEnv="HEALTHYDVR_NATIVE_MEDIA_HANDLE"
// Based on Dimm nvr.7 private media pipe. Separate from vendor DLL stdout.
func nativePipe(cmd *exec.Cmd)(*os.File,func(),error){
	r,w,e:=os.Pipe();if e!=nil{return nil,nil,e}
	h,e:=syscall.GetCurrentProcess();if e!=nil{r.Close();w.Close();return nil,nil,e}
	var inherited syscall.Handle
	e=syscall.DuplicateHandle(h,syscall.Handle(w.Fd()),h,&inherited,0,true,syscall.DUPLICATE_SAME_ACCESS);w.Close()
	if e!=nil{r.Close();return nil,nil,e}
	if cmd.SysProcAttr==nil{cmd.SysProcAttr=&syscall.SysProcAttr{}}
	cmd.SysProcAttr.AdditionalInheritedHandles=append(cmd.SysProcAttr.AdditionalInheritedHandles,inherited)
	cmd.Env=append(cmd.Environ(),nativeMediaEnv+"="+strconv.FormatUint(uint64(inherited),10))
	return r,func(){_ =syscall.CloseHandle(inherited)},nil
}
func nativeMediaWriter()(*os.File,error){
	raw:=os.Getenv(nativeMediaEnv);_ =os.Unsetenv(nativeMediaEnv)
	v,e:=strconv.ParseUint(raw,10,64);if e!=nil||v==0||v==^uint64(0){return nil,errors.New("invalid media handle")}
	h:=syscall.Handle(v);if e=syscall.SetHandleInformation(h,syscall.HANDLE_FLAG_INHERIT,0);e!=nil{return nil,e}
	f:=os.NewFile(uintptr(h),"native-media");if f==nil{return nil,errors.New("invalid media handle")};return f,nil
}
