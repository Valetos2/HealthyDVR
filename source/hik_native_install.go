package main

// SDK installer adapted from Dimm (MCT), HealthyDVR 0.0.9-nvr.10.
// The official SDK is obtained separately by the user; no vendor DLLs are distributed here.
import (
	"archive/zip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)
const nativeSDKVersion="6.1.11.40 build 20260922 Win64"
const nativeSDKArchive="EN-HCNetSDKV6.1.11.40_build20260922_win64.zip"
const nativeSDKHash="a2d450b0bcdc24fbeeb5a9ec59d383e8ccd46eceda1fec85c1b07b7e9b26cd4a"
//go:embed hik_native_manifest.json
var nativeManifestJSON []byte
var nativeManifest=func()map[string]string{var m map[string]string;if json.Unmarshal(nativeManifestJSON,&m)!=nil||len(m)!=35{panic("bad SDK manifest")};return m}()
var nativeGate sync.Mutex
var nativeInstalling bool
var nativeUsers int
type nativeSDKStatus struct{Version string;Verified,Total int;Installed,Loadable,Running bool;Message string}
func nativeSHA(path string)(string,error){
	f,e:=os.Open(path);if e!=nil{return "",e};defer f.Close()
	h:=sha256.New();if _,e=io.Copy(h,f);e!=nil{return "",e};return hex.EncodeToString(h.Sum(nil)),nil
}
func nativeInspect(dir string,manifest map[string]string)nativeSDKStatus{
	s:=nativeSDKStatus{Version:nativeSDKVersion,Total:len(manifest)}
	for n,want:=range manifest{
		p:=filepath.Join(dir,filepath.FromSlash(n))
		st,e:=os.Lstat(p);if e!=nil||!st.Mode().IsRegular()||st.Size()>64<<20{continue}
		if h,e:=nativeSHA(p);e==nil&&h==want{s.Verified++}
	}
	s.Installed=s.Verified==s.Total
	if s.Installed{s.Message="DLL проверены (SHA-256)"}else{s.Message="SDK отсутствует, неполный или не совпадает с проверенной версией"}
	return s
}
// Reserve SDK while a worker/check is active. Installation cannot race its launch.
func nativeReserve()(func(),error){
	nativeGate.Lock();defer nativeGate.Unlock()
	if nativeInstalling{return nil,errors.New("Установка Hikvision SDK ещё выполняется")}
	nativeUsers++
	return func(){nativeGate.Lock();nativeUsers--;nativeGate.Unlock()},nil
}
func nativeInstall(ctx context.Context,root,archive,expected string,manifest map[string]string,prefix string)error{
	h,e:=nativeSHA(archive);if e!=nil{return e};if h!=expected{return errors.New("SHA-256 оригинального ZIP не совпадает с манифестом")}
	z,e:=zip.OpenReader(archive);if e!=nil{return e};defer z.Close()
	stage,e:=os.MkdirTemp(root,"sdk.pending-");if e!=nil{return e};defer os.RemoveAll(stage)
	seen:=map[string]bool{}
	for _,entry:=range z.File{
		if e=ctx.Err();e!=nil{return e}
		if !strings.HasPrefix(entry.Name,prefix){continue}
		name:=strings.TrimPrefix(entry.Name,prefix);want,ok:=manifest[name];if !ok{continue}
		if seen[name]||entry.UncompressedSize64>64<<20||!entry.Mode().IsRegular(){return errors.New("unexpected SDK ZIP contents")}
		seen[name]=true;dst:=filepath.Join(stage,filepath.FromSlash(name))
		if e=os.MkdirAll(filepath.Dir(dst),0700);e!=nil{return e}
		in,e:=entry.Open();if e!=nil{return e}
		out,e:=os.OpenFile(dst,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if e!=nil{in.Close();return e}
		h:=sha256.New();n,e:=io.Copy(io.MultiWriter(out,h),io.LimitReader(in,(64<<20)+1));ce:=out.Close();in.Close()
		if e!=nil{return e};if ce!=nil{return ce}
		if n>64<<20||hex.EncodeToString(h.Sum(nil))!=want{return fmt.Errorf("SDK checksum mismatch: %s",name)}
	}
	if len(seen)!=len(manifest){return errors.New("SDK archive incomplete")}
	if e=ctx.Err();e!=nil{return e}
	target:=filepath.Join(root,"sdk")
	if nativeInspect(target,manifest).Installed{return nil}
	var backup string
	if _,e=os.Stat(target);e==nil{backup=filepath.Join(root,"sdk.previous-"+time.Now().Format("20060102-150405.000000"));if e=os.Rename(target,backup);e!=nil{return e}}else if !os.IsNotExist(e){return e}
	if e=os.Rename(stage,target);e!=nil{if backup!=""{if re:=os.Rename(backup,target);re!=nil{return fmt.Errorf("SDK install failed; previous preserved at %s",filepath.Base(backup))}};return e}
	return nil
}
func(a *app)serveNativeSDK(w http.ResponseWriter,r *http.Request){
	reply:=func(v any){_ =json.NewEncoder(w).Encode(v)}
	if runtime.GOOS!="windows"{reply(map[string]string{"error":"Hikvision Native SDK доступен только в Windows x64"});return}
	if r.Method==http.MethodGet{
		release,e:=nativeReserve();if e!=nil{reply(nativeSDKStatus{Version:nativeSDKVersion,Total:len(nativeManifest),Running:true,Message:"Установка SDK…"});return};defer release()
		s:=nativeInspect(filepath.Join(a.root,"sdk"),nativeManifest)
		if s.Installed&&r.URL.Query().Get("load")=="1"&&runtime.GOOS=="windows"{
			ctx,cancel:=context.WithTimeout(r.Context(),12*time.Second);defer cancel()
			if exe,e:=os.Executable();e==nil{cmd:=exec.CommandContext(ctx,exe,"--hik-native-check");cmd.Dir=filepath.Join(a.root,"sdk");configureCommand(cmd);s.Loadable=cmd.Run()==nil}
			if s.Loadable{s.Message="SDK: функции DLL доступны"}else{s.Message="DLL проверены, но загрузка SDK не удалась"}
		}
		reply(s);return
	}
	if r.Method!=http.MethodPost||r.URL.Query().Get("action")!="import"{http.Error(w,"Bad request",400);return}
	nativeGate.Lock()
	if nativeInstalling||nativeUsers>0||a.activeStreams()||a.jobCount()>0{nativeGate.Unlock();reply(map[string]string{"error":"Остановите камеры и дождитесь завершения операций"});return}
	nativeInstalling=true;done:=a.jobStart();nativeGate.Unlock()
	defer func(){nativeGate.Lock();nativeInstalling=false;nativeGate.Unlock();done()}()
	tmp,e:=os.CreateTemp(a.root,"sdk-upload-*.zip");if e!=nil{reply(map[string]string{"error":"Не удалось создать временный ZIP"});return}
	path:=tmp.Name();defer os.Remove(path)
	_,e=io.Copy(tmp,http.MaxBytesReader(w,r.Body,512<<20));ce:=tmp.Close()
	if e!=nil||ce!=nil{reply(map[string]string{"error":"Не удалось принять ZIP (макс. 512 МиБ)"});return}
	e=nativeInstall(r.Context(),a.root,path,nativeSDKHash,nativeManifest,strings.TrimSuffix(nativeSDKArchive,".zip")+"/lib/")
	if e!=nil{reply(map[string]string{"error":e.Error()});return}
	reply(map[string]bool{"ok":true})
}
