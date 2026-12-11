package main
// Adapted from Dimm nvr.10: decoded archive export, never described as a
// bit-exact original. Limits apply to both memory and disk usage.
import("context";"errors";"fmt";"math";"os";"path/filepath";"strings";"time")
func(a *app)nativeExport(ctx context.Context,q exportRequest)(file,warning string,err error){
	ff:=findFFmpeg(a.root);if ff==""{return "","",errors.New("Для MP4 установите FFmpeg")}
	from,e:=time.Parse(time.RFC3339,q.From);to,e2:=time.Parse(time.RFC3339,q.To)
	if e!=nil||e2!=nil||to.Sub(from)<time.Second||to.Sub(from)>120*time.Second||q.Mode!="h264"{return "","",errors.New("SDK MP4: перекодирование H.264, интервал 1–120 секунд")}
	select{case hikClipSlots<-struct{}{}:case <-ctx.Done():return "","",ctx.Err()};defer func(){<-hikClipSlots}()
	u,e:=baseURL(q.Address);if e!=nil{return "","",e}
	l,e:=a.newLogger(fmt.Sprintf("native-export-ch%d",q.Channel));if e!=nil{return "","",e};defer l.close();defer func(){if err!=nil{l.add("ERROR","hik.native.export.error",err.Error())}}()
	root:=filepath.Join(a.root,"exports");if e=os.MkdirAll(root,0700);e!=nil{return "","",e}
	tmp,e:=os.MkdirTemp(root,".native-export-");if e!=nil{return "","",e};defer os.RemoveAll(tmp)
	var stamps []float64;var first uint32;var audio []nativeTimedAudio;var total int64;atotal:=0
	q.Archive=true;q.Sub=false
	exportPart(ctx,1,1,q.Channel);exportStage(ctx,"Получение и декодирование SDK")
	_,e=a.nativeCapture(ctx,q.Options,u,l,true,func(k byte,stamp uint32,b []byte)error{
		if k=='m'{return nil}
		if k=='a'{if q.Sound{atotal+=len(b);if atotal>4<<20{return errors.New("export audio limit")};audio=append(audio,nativeTimedAudio{stamp,b})};return nil}
		w,h:=jpegSize(b);if w==0||h==0{return errors.New("invalid SDK JPEG")}
		if len(stamps)==0{first=stamp}
		t:=float64(int32(stamp-first))/1000
		if t<0||(len(stamps)>0&&t<stamps[len(stamps)-1]){return errors.New("nonmonotonic SDK export timestamps")}
		if (len(stamps)>0&&t==stamps[len(stamps)-1])||t>=to.Sub(from).Seconds(){return nil}
		total+=int64(len(b));if total>2<<30||len(stamps)>=12000{return errors.New("export disk or frame limit")}
		if e:=os.WriteFile(filepath.Join(tmp,fmt.Sprintf("f%06d.jpg",len(stamps))),b,0600);e!=nil{return e}
		stamps=append(stamps,t);exportMeasure(ctx,t,to.Sub(from).Seconds(),total);return nil
	})
	if e!=nil{return "","",e};if len(stamps)<2{return "","",errors.New("SDK export: недостаточно кадров")}
	tail:=math.Min(to.Sub(from).Seconds(),stamps[len(stamps)-1]+stamps[len(stamps)-1]/float64(len(stamps)-1));if tail<=0{return "","",errors.New("SDK export: нет длительности")}
	exportStage(ctx,"Синхронизация звука")
	audioBytes:=nativeAlignAudio(audio,first,tail)
	if e=nativeMux(ctx,ff,tmp,stamps,tail,audioBytes);e!=nil{return "","",e}
	file=filepath.Join(root,fmt.Sprintf("NVR-CH%02d-%s-%d.mp4",q.Channel,from.UTC().Format("20060102-150405Z"),time.Now().UnixNano()))
	exportStage(ctx,"Проверка MP4 и сохранение")
	if e=exportValidate(filepath.Join(tmp,"output.mp4"));e!=nil{return "","",e}
	if e=os.Rename(filepath.Join(tmp,"output.mp4"),file);e!=nil{return "","",e}
	warning=fmt.Sprintf("Перекодировано; %.2f с, абсолютное время не подтверждено",tail)
	if q.Sound&&len(audioBytes)==0{warning+="; аудиокадры не получены"};if tail<to.Sub(from).Seconds()-.5{warning+="; интервал неполный"}
	l.add("INFO","hik.native.export.end",map[string]any{"frames":len(stamps),"duration":tail,"audio_bytes":len(audioBytes)})
	return file,warning,nil
}
func nativeMux(ctx context.Context,ff,tmp string,stamps []float64,tail float64,audio []byte)error{
	var list strings.Builder;list.WriteString("ffconcat version 1.0\n")
	for i,t:=range stamps{end:=tail;if i+1<len(stamps){end=stamps[i+1]};fmt.Fprintf(&list,"file f%06d.jpg\noption framerate 1000\nduration %.6f\n",i,math.Max(.001,end-t))}
	fmt.Fprintf(&list,"file f%06d.jpg\noption framerate 1000\n",len(stamps)-1)
	if e:=os.WriteFile(filepath.Join(tmp,"frames.ffconcat"),[]byte(list.String()),0600);e!=nil{return e}
	args:=[]string{"-hide_banner","-loglevel","error","-nostdin","-f","concat","-safe","0","-i","frames.ffconcat"}
	if len(audio)>0{if e:=os.WriteFile(filepath.Join(tmp,"audio.ulaw"),audio,0600);e!=nil{return e};args=append(args,"-f","mulaw","-ar","8000","-ac","1","-i","audio.ulaw")}
	args=append(args,"-map","0:v:0","-c:v","libx264","-preset","veryfast","-threads","2","-crf","20","-pix_fmt","yuv420p","-fps_mode","vfr")
	if len(audio)>0{args=append(args,"-map","1:a:0","-c:a","aac","-b:a","64k")}else{args=append(args,"-an")}
	args=append(args,"-t",fmt.Sprintf("%.3f",tail),"-movflags","+faststart","output.mp4")
	exportStage(ctx,"Перекодирование H.264 и звук")
	if _,e:=exportFF(ctx,ff,tmp,args,tail);e!=nil{return errors.New("FFmpeg: не удалось сформировать MP4")};return nil
}
