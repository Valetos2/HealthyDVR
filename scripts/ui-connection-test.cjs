// Execute the actual single-line functions involved in connection cleanup.
// DOM/network stubs deliberately do not define refreshSpeakers: a missing
// function must fail this test even when the file is syntactically valid.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const html=fs.readFileSync('source/ui.html','utf8');
function line(name){
 const re=new RegExp('^(?:async )?function '+name+'\\([^\\n]*$','m');
 const m=html.match(re);assert.ok(m,'Missing function '+name);return m[0]
}
const muteStart=html.indexOf('function mute(){'),muteEnd=html.indexOf('async function toggleAudio(',muteStart);
assert.ok(muteStart>=0&&muteEnd>muteStart,'mute bounds');
const code=[line('refreshSpeakers'),line('layout'),line('clearConnection'),html.slice(muteStart,muteEnd)].join('\n');
const elements=new Map(),node=()=>({hidden:false,style:{setProperty(){}},classList:{toggle(){}},append(){}});
const stub={
 selected:new Map(),audioID:null,wallAudio:null,archiveOwner:null,liveBroker:{drain:async()=>{}},mode:'live',wallWindows:new Map(),authenticated:true,sessionV2:false,
 records:new Map(),indexCache:new Map(),calCache:new Map(),exportMarks:new Map(),calendarDays:new Set(),
 calendarLoaded:true,day:'2026-01-01',position:100,windowStart:50,firstArchive:false,channelsKnown:true,
 $:id=>{if(!elements.has(id))elements.set(id,node());return elements.get(id)},
 tileRects:n=>Array.from({length:n},()=>({x:0,y:0,w:1920,h:1080})),
 applyAspect(){},renderButtons(){},requestAnimationFrame:f=>f(),syncStatsHeight(){},
 stopDahuaClip(){},invalidateOldest(){},resetAudio(){},resetArchive(){},
 closeWall(){},stopLive:async x=>{x.live=false},clearImage(){},drawCalendar(){},drawTimeline(){}
};
const c=vm.createContext(stub);vm.runInContext(code,c);
(async()=>{
 await c.clearConnection();assert.equal(c.authenticated,false);assert.equal(c.selected.size,0);
 const speaker={...node()},tile={ch:1,el:{...node(),remove(){}},speaker,live:true};
 c.selected.set(1,tile);c.audioID=1;c.refreshSpeakers();assert.equal(speaker.textContent,'🔊');
 c.layout();c.mute();assert.equal(c.audioID,null);assert.equal(speaker.textContent,'🔇');
 await c.clearConnection();assert.equal(c.selected.size,0);assert.equal(tile.live,false);
 console.log('UI connection cleanup and speaker regression PASS');
})().catch(e=>{console.error(e);process.exitCode=1});
