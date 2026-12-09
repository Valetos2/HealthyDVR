//go:build !windows
package main
import("errors";"os";"os/exec")
func nativePipe(cmd *exec.Cmd)(*os.File,func(),error){return nil,nil,errors.New("Hikvision native SDK requires Windows x64")}
func nativeWorker(root string)int{return 1}
func nativeCheck(root string)int{return 1}
