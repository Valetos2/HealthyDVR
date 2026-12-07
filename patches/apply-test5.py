#!/usr/bin/env python3
"""Apply test5 to the public HealthyDVR 0.0.6-test4 source tree."""
from pathlib import Path
import sys
root = Path(sys.argv[1] if len(sys.argv)>1 else 'source')
def edit(file,old,new):
 p=root/file; s=p.read_text(encoding='utf-8'); assert s.count(old)==1,(file,old[:80],s.count(old)); p.write_text(s.replace(old,new,1),encoding='utf-8')
edit('main.go','const version = "0.0.6-test4"','const version = "0.0.6-test5"\nconst maxChannels = 32')
edit('main.go','n > 16 {','n > maxChannels {')
edit('main.go','ids := []int{}\n\tfor _, ch := range r.Ch {\n\t\tids = append(ids, ch.ID)\n\t}\n\tl.add("INFO", "channels.enumerated", ids)\n\treturn r.Ch','ids := []int{}\n\tchannels := make([]Channel, 0, maxChannels)\n\tseen := map[int]bool{}\n\tfor _, ch := range r.Ch {\n\t\tif ch.ID < 1 || ch.ID > 1024 || seen[ch.ID] { continue }; seen[ch.ID] = true\n\t\tids = append(ids, ch.ID); channels = append(channels, ch)\n\t}\n\tl.add("INFO", "channels.enumerated", ids)\n\treturn channels')
edit('mosaic.go','if n == 3 {\n\t\treturn []tileRect{{0, 0, w * 2 / 3, h}, {w * 2 / 3, 0, w / 3, h / 2}, {w * 2 / 3, h / 2, w / 3, h / 2}}\n\t}\n\tcols := int(math.Ceil(math.Sqrt(float64(n))))\n\trows := (n + cols - 1) / cols\n\tww, hh := w/cols/2*2, h/rows/2*2\n\tv := make([]tileRect, n)\n\tfor i := range v {\n\t\tv[i] = tileRect{i % cols * ww, i / cols * hh, ww, hh}\n\t}\n\treturn v','''if n <= 0 { return nil }
	cols := int(math.Round(math.Sqrt(float64(n))))
	if n == 2 { cols = 2 }
	rows := make([]int, cols)
	base, rem := n/cols, n%cols
	total := 0.0
	for c := range rows { rows[c] = base; if c >= cols-rem { rows[c]++ }; total += 1/float64(rows[c]) }
	x := make([]int, cols+1); sum := 0.0
	for c,r := range rows { sum += 1/float64(r); x[c+1] = int(math.Round(float64(w)*sum/total/2))*2 }; x[cols] = w
	v := make([]tileRect,0,n)
	for r := 0; r <= base; r++ { for c,k := range rows { if r >= k { continue }; y0 := int(math.Round(float64(h)*float64(r)/float64(k)/2))*2; y1 := int(math.Round(float64(h)*float64(r+1)/float64(k)/2))*2; v = append(v,tileRect{x[c],y0,x[c+1]-x[c],y1-y0}) } }
	return v''')
edit('mosaic.go','len(q.Channels) > 16','len(q.Channels) > maxChannels')
edit('mosaic.go','Композиция: 2–16 камер','Композиция: 2–32 камеры')
edit('mosaic.go','warnings := []string{"Синхронизация по запрошенному времени, точность до кадра пока не гарантируется."}','''filterOption, e := mosaicFilterOption(ctx, ff, tmp)
	if e != nil { return "", "", e }
	l.add("INFO", "mosaic.filter_option", filterOption)
	warnings := []string{"Синхронизация по запрошенному времени, точность до кадра пока не гарантируется."}''')
edit('mosaic.go','args[i] = "-filter_complex_script"','args[i] = filterOption')
edit('mosaic.go','// DVR index boundaries are rounded;', '''// Probe the actual executable before downloading any recordings. FFmpeg 7+
// can read the graph with -/filter_complex; older builds use the legacy flag.
func mosaicFilterOption(ctx context.Context, ff, dir string) (string, error) {
	name := "filter-probe.txt"
	path := filepath.Join(dir, name)
	if e := os.WriteFile(path, []byte("[0:v]null[out]"), 0600); e != nil { return "", e }
	defer os.Remove(path)
	var failures []string
	for _, option := range []string{"-/filter_complex", "-filter_complex_script"} {
		pc, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(pc, ff, "-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", "color=s=16x16:r=1", option, name, "-map", "[out]", "-frames:v", "1", "-f", "null", "-")
		cmd.Dir = dir; configureCommand(cmd)
		b, e := cmd.CombinedOutput(); cancel()
		if e == nil { return option, nil }
		failures = append(failures, fmt.Sprintf("%s: %v: %s", option, e, strings.TrimSpace(string(b))))
		if ctx.Err() != nil { return "", ctx.Err() }
	}
	return "", fmt.Errorf("FFmpeg не смог прочитать фильтры композиции: %s", strings.Join(failures, "\\n"))
}

// DVR index boundaries are rounded;''')
edit('ui.html','<title>HealthyDVR 0.0.6-test4</title>','<title>HealthyDVR 0.0.6-test5</title>')
edit('ui.html','<small>0.0.6-test4</small>','<small>0.0.6-test5</small>')
edit('ui.html','<div id="channels" class="row"></div><span class="spacer"></span>','<div id="channelStrip"><div id="channels" class="row"></div></div>')
edit('ui.html','<div class="viewarea"><section><div id="grid"','<div class="viewarea"><section id="videoPanel"><div id="grid"')
edit('ui.html','selected.size>=16','selected.size>=32')
edit('ui.html','available=v.channels.slice().sort((a,b)=>a.id-b.id);','available=v.channels.slice().sort((a,b)=>a.id-b.id).slice(0,32);')
edit('ui.html','ch.replaceChildren(...available.map(c=>','let previousScroll=$(\'channelStrip\').scrollLeft;ch.replaceChildren(...available.map(c=>')
edit('ui.html','return b}))}$(\'empty\')','return b}));$(\'channelStrip\').scrollLeft=previousScroll;requestAnimationFrame(updateChannelFade)}$(\'empty\')')
edit('ui.html','function layout(){let arr=Array.from(selected.values());let g=$(\'grid\');g.classList.toggle(\'hero\',arr.length===3);g.style.setProperty(\'--cols\',arr.length<=1?1:arr.length<=4?2:Math.ceil(Math.sqrt(arr.length)));for(let x of arr)g.append(x.el);$(\'empty\').hidden=arr.length>0;refreshSpeakers();renderButtons()}','''// Same normalized rectangles as the composed MP4 (even pixel boundaries).
function tileRects(n,w=1920,h=1080){if(!n)return [];let cols=n===2?2:Math.round(Math.sqrt(n)),base=Math.floor(n/cols),rem=n%cols,rows=Array.from({length:cols},(_,c)=>base+(c>=cols-rem?1:0)),total=rows.reduce((s,k)=>s+1/k,0),x=[0],sum=0;for(let k of rows){sum+=1/k;x.push(Math.round(w*sum/total/2)*2)}x[cols]=w;let v=[];for(let r=0;r<=base;r++)for(let c=0;c<cols;c++){let k=rows[c];if(r>=k)continue;let y0=Math.round(h*r/k/2)*2,y1=Math.round(h*(r+1)/k/2)*2;v.push({x:x[c],y:y0,w:x[c+1]-x[c],h:y1-y0})}return v}
function layout(){let arr=Array.from(selected.values()),g=$('grid'),rects=tileRects(arr.length);g.classList.toggle('populated',arr.length>0);g.classList.toggle('compact',arr.length>4);for(let i=0;i<arr.length;i++){let x=arr[i],r=rects[i];x.el.style.setProperty('--x',r.x/1920*100+'%');x.el.style.setProperty('--y',r.y/1080*100+'%');x.el.style.setProperty('--w',r.w/1920*100+'%');x.el.style.setProperty('--h',r.h/1080*100+'%');g.append(x.el)}$('empty').hidden=arr.length>0;refreshSpeakers();renderButtons();requestAnimationFrame(syncStatsHeight)}
function syncStatsHeight(){let panel=$('videoPanel');if(panel)$('statsSide').style.height=Math.ceil(panel.getBoundingClientRect().height)+'px'}
new ResizeObserver(syncStatsHeight).observe($('videoPanel'));
const strip=$('channelStrip');let channelDrag=null,suppressChannelClick=false;
function updateChannelFade(){let max=strip.scrollWidth-strip.clientWidth;strip.classList.toggle('fadeLeft',strip.scrollLeft>1);strip.classList.toggle('fadeRight',strip.scrollLeft<max-1)}
strip.addEventListener('scroll',updateChannelFade,{passive:true});new ResizeObserver(updateChannelFade).observe(strip);
strip.addEventListener('wheel',e=>{if(strip.scrollWidth<=strip.clientWidth)return;strip.scrollLeft+=Math.abs(e.deltaX)>Math.abs(e.deltaY)?e.deltaX:e.deltaY*(e.deltaMode===1?16:e.deltaMode===2?strip.clientWidth:1);e.preventDefault()},{passive:false});
strip.addEventListener('pointerdown',e=>{if(e.button!==0||strip.scrollWidth<=strip.clientWidth)return;suppressChannelClick=false;channelDrag={id:e.pointerId,x:e.clientX,left:strip.scrollLeft,moved:false}});
window.addEventListener('pointermove',e=>{let d=channelDrag;if(!d||e.pointerId!==d.id)return;let dx=e.clientX-d.x;if(!d.moved&&Math.abs(dx)>3){d.moved=true;strip.classList.add('dragging');try{strip.setPointerCapture(e.pointerId)}catch{}}if(d.moved){strip.scrollLeft=d.left-dx;e.preventDefault()}});
function endChannelDrag(e){let d=channelDrag;if(!d||e.pointerId!==d.id)return;suppressChannelClick=d.moved;channelDrag=null;strip.classList.remove('dragging');if(strip.hasPointerCapture(e.pointerId))strip.releasePointerCapture(e.pointerId);if(suppressChannelClick)setTimeout(()=>{suppressChannelClick=false},0)}
window.addEventListener('pointerup',endChannelDrag);window.addEventListener('pointercancel',endChannelDrag);
strip.addEventListener('click',e=>{if(suppressChannelClick){e.preventDefault();e.stopImmediatePropagation();suppressChannelClick=false}},true);''')
edit('ui.html','</style>','''/* Channel rail and rectangular camera wall. */
#channelStrip{flex:1;min-width:0;overflow-x:auto;overflow-y:hidden;scrollbar-width:none;user-select:none;touch-action:pan-y;--fadeL:0px;--fadeR:0px;mask-image:linear-gradient(to right,transparent,#000 var(--fadeL),#000 calc(100% - var(--fadeR)),transparent)}
#channelStrip::-webkit-scrollbar{display:none}#channelStrip.fadeLeft{--fadeL:24px}#channelStrip.fadeRight{--fadeR:24px}
#channelStrip.dragging,#channelStrip.dragging button{cursor:grabbing}#channels{flex-wrap:nowrap;width:max-content;min-width:100%;gap:8px;cursor:grab}#channels button{flex:none;min-width:36px}#ff{flex:none}
.mainarea{align-items:flex-start}.statsSide{align-self:flex-start;max-height:none}.statContent{max-height:none;min-height:0;overflow:auto}.statToggle{height:100%}
.grid.populated{display:block;position:relative;aspect-ratio:16/9}.grid.populated .tile{position:absolute;left:var(--x);top:var(--y);width:calc(var(--w) - 3px);height:calc(var(--h) - 3px)}.grid.populated .screen{aspect-ratio:auto;min-height:0}.grid.compact .controls{flex:none;flex-wrap:nowrap;overflow-x:auto;scrollbar-width:thin;padding:3px;gap:3px}.grid.compact .controls>*{flex:none}.grid.compact .controls button,.grid.compact .controls select{font-size:11px;padding:3px}.grid.compact .overlay{padding:3px;font-size:clamp(8px,1vw,15px)}.grid.compact .overlay.gap{font-size:clamp(8px,1.3vw,20px)}
.grid.populated .tile:fullscreen{inset:0!important;width:100%!important;height:100%!important}.grid.populated .tile:fullscreen .controls{flex-wrap:wrap;font-size:14px}
@media(max-width:850px){.mainarea{align-items:stretch}.statsSide{align-self:stretch}.statToggle{height:auto}.grid.compact .controls{padding:1px}.grid.compact .controls button,.grid.compact .controls select{font-size:10px;padding:2px}}
</style>''')
edit('ui.html',"$('password').onchange=()=>{$('connectStatus').textContent=''};","$('password').onchange=()=>{$('connectStatus').textContent=''};$('password').addEventListener('keydown',e=>{if(e.key==='Enter'&&!e.isComposing&&!e.repeat){e.preventDefault();if(!$('connect').disabled)$('connect').click()}});")
edit('ui.html','available=s.Channels.slice().sort((a,b)=>a.id-b.id);','available=s.Channels.slice().sort((a,b)=>a.id-b.id).slice(0,32);')
edit('mosaic_test.go','import (\n','import (\n\t"context"\n\t"runtime"\n')
edit('mosaic_test.go','c = exec.Command(ff, mosaicArgs(q, parts, gap, out, duration)...)','''option, e := mosaicFilterOption(context.Background(), ff, dir)
	if e != nil { t.Fatal(e) }
	args := mosaicArgs(q, parts, gap, out, duration)
	for i := 0; i+1 < len(args); i++ { if args[i] == "-filter_complex" { if e := os.WriteFile(filepath.Join(dir,"filters.txt"),[]byte(args[i+1]),0600); e != nil {t.Fatal(e)}; args[i],args[i+1]=option,"filters.txt"; break } }
	c = exec.Command(ff, args...); c.Dir=dir''')
p=root/'mosaic_test.go';p.write_text(p.read_text(encoding='utf-8')+'''
func TestAllMosaicLayouts(t *testing.T) {
 for _,size:=range [][2]int{{1920,1080},{3840,2160}} { w,h:=size[0],size[1]; for n:=1;n<=maxChannels;n++ {
  rs:=tileRects(n,w,h); if len(rs)!=n {t.Fatal(n,len(rs))}; area:=0
  for i,r:=range rs { if r.X<0||r.Y<0||r.W<=0||r.H<=0||r.X+r.W>w||r.Y+r.H>h||(r.X|r.Y|r.W|r.H)&1!=0 {t.Fatal(n,r)}; area+=r.W*r.H
   for _,s:=range rs[:i] { if r.X<s.X+s.W&&s.X<r.X+r.W&&r.Y<s.Y+s.H&&s.Y<r.Y+r.H {t.Fatal("overlap",n,r,s)} }
  }; if area!=w*h {t.Fatal("uncovered pixels",n,area)}
 }}
}
func TestLegacyFilterFallback(t *testing.T) {
 if runtime.GOOS=="windows" {t.Skip("shell fixture")}; dir:=t.TempDir(); ff:=filepath.Join(dir,"fake-ffmpeg")
 if e:=os.WriteFile(ff,[]byte("#!/bin/sh\\nfor a in \\"$@\\"; do\\n case \\"$a\\" in -/filter_complex) exit 1;; -filter_complex_script) exit 0;; esac\\ndone\\nexit 1\\n"),0700);e!=nil{t.Fatal(e)}
 if option,e:=mosaicFilterOption(context.Background(),ff,dir);e!=nil||option!="-filter_complex_script" {t.Fatal(option,e)}
}
''',encoding='utf-8')
