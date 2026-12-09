package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"
)

var errPreviewGPU=errors.New("D3D11VA preview decoder failed")
var errPreviewStalled=errors.New("preview decoder stopped producing frames")
var errPreviewExited=errors.New("preview decoder exited")

func previewThreads(o Options) string {
	switch o.CPUThreads {case 1,2:return strconv.Itoa(o.CPUThreads)}
	return "0"
}
func previewGPU(o Options)bool{return runtime.GOOS!="darwin"&&o.Decoder=="d3d11va"&&!o.Archive}
func previewInputArgs(o Options)[]string{
	a:=[]string{"-threads",previewThreads(o)}
	if previewGPU(o){a=append(a,"-hwaccel","d3d11va","-hwaccel_output_format","d3d11")}
	return a
}
func previewFilter(o Options)string{
	f:="showinfo=checksum=0"
	// Explicit hardware surfaces + hwdownload prevent silent software
	// fallback being advertised as GPU. 8-bit NV12 only in this test.
	if previewGPU(o){f="hwdownload,format=nv12,"+f}
	if o.Archive{return "fps=10,"+f+",scale='min(1280,iw)':-2"}
	if o.PreviewFPS==5||o.PreviewFPS==10{f+=fmt.Sprintf(",fps=%d",o.PreviewFPS)}
	return f+",scale='min(1280,iw)':-2"
}
func previewMode(o Options)string{
	if previewGPU(o){return "D3D11VA (проверка)"}
	return "CPU ("+previewThreads(o)+")"
}
func (a *app) previewWatch(ctx context.Context,base int64,l *logger,fail func(error)) {
	last,lastAt:=base,time.Now()
	t:=time.NewTicker(time.Second);defer t.Stop()
	for{
		select{
		case <-ctx.Done():return
		case <-t.C:
			a.mu.Lock();n:=a.s.Frames;a.mu.Unlock()
			if n!=last{last=n;lastAt=time.Now()}
			limit:=20*time.Second;if n==base{limit=30*time.Second}
			if time.Since(lastAt)>limit{
				l.add("WARN","decoder.watchdog",map[string]any{"seconds_without_frame":time.Since(lastAt).Seconds(),"frames":n-base})
				fail(errPreviewStalled);return
			}
		}
	}
}
