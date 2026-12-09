package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Finder-launched applications do not normally inherit the interactive shell's
// Homebrew PATH. Settings, logs and exports must be outside the signed bundle.
func macDataRoot()(string,error){
	p,e:=os.UserConfigDir();if e!=nil{return "",e}
	p=filepath.Join(p,"HealthyDVR")
	if e=os.MkdirAll(p,0700);e!=nil{return "",e}
	return p,nil
}
func ffExecutable(path,platform string)bool{
	st,e:=os.Stat(path)
	return e==nil&&st.Mode().IsRegular()&&(platform=="windows"||st.Mode().Perm()&0111!=0)
}
func ffLocalCandidates(root,platform string)[]string{
	names:=[]string{"ffmpeg"};if platform=="windows"{names=[]string{"ffmpeg.exe","ffmpeg"}}
	out:=[]string{}
	for _,n:=range names{for _,d:=range []string{root,filepath.Join(root,"bin")}{out=append(out,filepath.Join(d,n))}}
	return out
}
func findFFmpeg(root string)string{
	for _,p:=range ffLocalCandidates(root,runtime.GOOS){if ffExecutable(p,runtime.GOOS){return p}}
	if runtime.GOOS=="darwin"{
		for _,p:=range []string{"/opt/homebrew/bin/ffmpeg","/usr/local/bin/ffmpeg"}{if ffExecutable(p,runtime.GOOS){return p}}
	}
	p,e:=exec.LookPath("ffmpeg");if e!=nil{return ""};return p
}
