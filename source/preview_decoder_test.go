package main
import("runtime";"strings";"testing")
func TestPreviewDecoderSettings(t *testing.T){
	o:=Options{CPUThreads:2,PreviewFPS:10}
	if strings.Join(previewInputArgs(o)," ")!="-threads 2"||!strings.Contains(previewFilter(o),"fps=10,scale="){t.Fatal("CPU settings")}
	o.Decoder="d3d11va";if runtime.GOOS=="darwin"{if previewGPU(o)||strings.Contains(strings.Join(previewInputArgs(o)," "),"d3d11"){t.Fatal("Windows decoder on Mac")};return};if !strings.Contains(strings.Join(previewInputArgs(o)," "),"-hwaccel_output_format d3d11")||!strings.HasPrefix(previewFilter(o),"hwdownload,format=nv12,"){t.Fatal("GPU verification path")}
	o.Archive=true;if previewGPU(o)||strings.Contains(previewFilter(o),"hwdownload"){t.Fatal("archive must remain CPU")}
}
