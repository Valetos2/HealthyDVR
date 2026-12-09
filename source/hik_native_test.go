//go:build amd64
package main
import("archive/zip";"bytes";"context";"crypto/sha256";"encoding/hex";"image";"os";"path/filepath";"testing";"time";"unsafe")
func TestNativeABI(t *testing.T){
	var d nativeDeviceInfo;var p nativePreviewInfo;var v nativeVOD;var s nativeStreamInfo
	if unsafe.Sizeof(d)!=80||unsafe.Offsetof(d.StartDigital)!=66||unsafe.Sizeof(p)!=288||unsafe.Offsetof(p.Window)!=16||unsafe.Offsetof(p.DisplayBuffers)!=68{t.Fatal("preview ABI")}
	if unsafe.Sizeof(s)!=72||unsafe.Sizeof(v)!=168||unsafe.Offsetof(v.From)!=76||unsafe.Offsetof(v.To)!=100||unsafe.Offsetof(v.Window)!=128||unsafe.Offsetof(v.FileIndex)!=140||unsafe.Offsetof(v.Reserved)!=149{t.Fatal("archive ABI")}
}
func TestNativePacketAndScale(t *testing.T){
	var b bytes.Buffer
	if e:=nativePacket(&b,'v',123,[]byte{1,2,3});e!=nil{t.Fatal(e)}
	k,s,p,e:=nativeRead(&b);if e!=nil||k!='v'||s!=123||!bytes.Equal(p,[]byte{1,2,3}){t.Fatal(k,s,p,e)}
	if e=nativePacket(&b,'m',0,[]byte{1,2,3});e!=nil{t.Fatal(e)};if _,_,_,e=nativeRead(&b);e==nil{t.Fatal("invalid metadata accepted")}
	im:=image.NewYCbCr(image.Rect(0,0,1920,1080),image.YCbCrSubsampleRatio420)
	out:=nativeScale(im,640,360);if out.Rect.Dx()!=640||out.Rect.Dy()!=360{t.Fatal(out.Rect)}
	if nativeScale(out,1920,1080)!=out{t.Fatal("upscaling")}
	w,h:=nativeDimensions(nativeBounds(99999,99999));if w!=1920||h!=1080{t.Fatal(w,h)}
}
func TestNativeAudioAndTime(t *testing.T){
	if b:=nativePCM(make([]byte,16),101,16000);!bytes.Equal(b,[]byte{255,255,255,255}){t.Fatal(b)}
	if nativePCM(make([]byte,16),101,44100)!=nil{t.Fatal("unsupported rate")}
	a:=nativeAlignAudio([]nativeTimedAudio{{100,[]byte{1,2,3,4}},{102,[]byte{9,8}}},100,.004)
	if len(a)!=32||a[0]!=1||a[4]!=255||a[16]!=9{t.Fatal(a)}
	v,_:=time.Parse(time.RFC3339,"2026-07-09T10:00:00Z");if d:=nativeTime(v);d.Hour!=10||d.Day!=9{t.Fatal(d)}
}
func TestNativeInstallSynthetic(t *testing.T){
	root:=t.TempDir();archive:=filepath.Join(root,"sdk.zip");var buf bytes.Buffer;z:=zip.NewWriter(&buf)
	p:=[]byte("synthetic dll, never load");h:=sha256.Sum256(p);manifest:=map[string]string{"HCNetSDK.dll":hex.EncodeToString(h[:])}
	w,e:=z.Create("official/lib/HCNetSDK.dll");if e!=nil{t.Fatal(e)};if _,e=w.Write(p);e!=nil{t.Fatal(e)};if e=z.Close();e!=nil{t.Fatal(e)}
	if e=os.WriteFile(archive,buf.Bytes(),0600);e!=nil{t.Fatal(e)}
	hash:=sha256.Sum256(buf.Bytes());if e=nativeInstall(context.Background(),root,archive,hex.EncodeToString(hash[:]),manifest,"official/lib/");e!=nil{t.Fatal(e)}
	if !nativeInspect(filepath.Join(root,"sdk"),manifest).Installed{t.Fatal("installation not verified")}
	if e=nativeInstall(context.Background(),root,archive,"bad",manifest,"official/lib/");e==nil{t.Fatal("wrong checksum accepted")}
}
