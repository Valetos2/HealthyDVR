package main

import(
	"encoding/binary"
	"errors"
	"image"
	"io"
	"regexp"
	"time"
)
var nativeKeyPattern=regexp.MustCompile("^[A-Za-z0-9]{6,12}$")
func validNativeKey(k string)bool{return k==""||nativeKeyPattern.MatchString(k)}
type nativeRequest struct{
	Host,User,Password,Key string
	Port,Channel,FPS,Width,Height int
	Sub,Archive,FullSize bool
	From,To string
}
type nativeSize struct{Width,Height int}
func nativeTransport(o Options)bool{return o.Vendor=="hikvision"&&o.Transport=="native"}
func nativePort(o Options)int{if o.SDKPort==0{return 8000};return o.SDKPort}
func nativeBounds(w,h int)uint64{
	if w<=0||h<=0{w,h=960,540}
	// Round to 64 pixels to avoid constant reallocations during resizing.
	w=min(1920,max(128,((min(1920,w)+63)/64)*64));h=min(1080,max(96,((min(1080,h)+63)/64)*64))
	return uint64(w)<<32|uint64(h)
}
func nativeDimensions(v uint64)(int,int){return int(v>>32),int(v&0xffffffff)}
func nativeYV12(b []byte,w,h int)(*image.YCbCr,error){
	if w<2||h<2||w>8192||h>8192||w%2!=0||h%2!=0||w*h>32<<20{return nil,errors.New("unsupported frame dimensions")}
	n:=w*h;c:=n/4;if len(b)!=n+2*c{return nil,errors.New("unexpected YV12 size")}
	return &image.YCbCr{Y:b[:n],Cr:b[n:n+c],Cb:b[n+c:],YStride:w,CStride:w/2,SubsampleRatio:image.YCbCrSubsampleRatio420,Rect:image.Rect(0,0,w,h)},nil
}
func nativeScale(src *image.YCbCr,mw,mh int)*image.YCbCr{
	w,h:=src.Rect.Dx(),src.Rect.Dy();if w<=mw&&h<=mh{return src}
	nw,nh:=w,h
	if nw>mw{nh=nh*mw/nw;nw=mw};if nh>mh{nw=nw*mh/nh;nh=mh}
	nw=max(2,nw&^1);nh=max(2,nh&^1)
	dst:=image.NewYCbCr(image.Rect(0,0,nw,nh),image.YCbCrSubsampleRatio420)
	scale:=func(d,s []byte,dw,dh,sw,sh,ds,ss int){xs:=make([]int,dw);for x:=range xs{xs[x]=x*sw/dw};for y:=0;y<dh;y++{row:=s[y*sh/dh*ss:];dr:=d[y*ds:];for x,sx:=range xs{dr[x]=row[sx]}}}
	scale(dst.Y,src.Y,nw,nh,w,h,dst.YStride,src.YStride)
	scale(dst.Cb,src.Cb,nw/2,nh/2,w/2,h/2,dst.CStride,src.CStride)
	scale(dst.Cr,src.Cr,nw/2,nh/2,w/2,h/2,dst.CStride,src.CStride)
	return dst
}
func nativeMuLaw(v int)byte{
	sign:=0;if v<0{sign=128;v=-v};v=min(v,32635)+132;exp:=7
	for exp>0&&v&(1<<(exp+7))==0{exp--};return byte(^(sign|exp<<4|((v>>(exp+3))&15)))
}
func nativePCM(b []byte,typ,rate int32)[]byte{
	if rate<8000||rate>48000||rate%8000!=0{return nil}
	stride:=1;if typ==101{stride=2}else if typ!=100{return nil}
	factor:=int(rate/8000);out:=make([]byte,len(b)/(stride*factor))
	for i:=range out{sum:=0;for j:=0;j<factor;j++{k:=(i*factor+j)*stride;if stride==2{sum+=int(int16(binary.LittleEndian.Uint16(b[k:])))}else{sum+=(int(b[k])-128)*256}};out[i]=nativeMuLaw(sum/factor)}
	return out
}
// Same timestamp convention as Dimm nvr.8: pass recorder wall-clock fields
// through; no hardcoded Riga timezone conversion. Verify on other firmware.
func nativeTime(t time.Time)nativeDate{t=t.UTC();return nativeDate{uint32(t.Year()),uint32(t.Month()),uint32(t.Day()),uint32(t.Hour()),uint32(t.Minute()),uint32(t.Second())}}
func nativePacket(w io.Writer,k byte,stamp uint32,b []byte)error{
	if len(b)==0||len(b)>16<<20{return errors.New("invalid native packet size")}
	var h [9]byte;h[0]=k;binary.LittleEndian.PutUint32(h[1:5],uint32(len(b)));binary.LittleEndian.PutUint32(h[5:],stamp)
	if n,e:=w.Write(h[:]);e!=nil{return e}else if n!=len(h){return io.ErrShortWrite}
	if n,e:=w.Write(b);e!=nil{return e}else if n!=len(b){return io.ErrShortWrite};return nil
}
func nativeRead(r io.Reader)(byte,uint32,[]byte,error){
	var h [9]byte;if _,e:=io.ReadFull(r,h[:]);e!=nil{return 0,0,nil,e}
	n:=binary.LittleEndian.Uint32(h[1:5]);k:=h[0]
	if n==0||n>16<<20||(k!='v'&&k!='a'&&k!='m')||(k=='a'&&n>65536)||(k=='m'&&n!=8){return 0,0,nil,errors.New("invalid native IPC packet")}
	b:=make([]byte,int(n));_,e:=io.ReadFull(r,b);return k,binary.LittleEndian.Uint32(h[5:]),b,e
}
