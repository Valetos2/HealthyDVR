const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const html=fs.readFileSync('source/ui.html','utf8');
function section(a,b){let i=html.indexOf(a),j=html.indexOf(b,i);assert.ok(i>=0&&j>i,a);return html.slice(i,j)}
const calls=[],ctx=vm.createContext({clearTimeout(){},Map,Set,Promise,Error});
vm.runInContext(section('function createLiveBroker(','function liveSourceKey('),ctx);
(async()=>{
 const b=ctx.createLiveBroker(async(s,o)=>calls.push(['start',s,o]),async s=>calls.push(['stop',s]),2);
 const a={},w={},other={};let [r1,r2]=await Promise.all([b.acquire(a,'cam1/main',1),b.acquire(w,'cam1/main',1)]);
 assert.equal(r1,r2);assert.equal(calls.length,1);assert.equal(r1.owners.size,2);
 await b.release(a);assert.equal(calls.length,1);assert.equal(b.members.get(w),r1);
 let r3=await b.acquire(other,'cam1/sub',2);assert.notEqual(r3.slot,r1.slot);
 await assert.rejects(b.acquire({},'cam2/main',3),/лимит/);
 await b.release(w);assert.deepEqual(calls.at(-1),['stop',r1.slot]);
 await b.drain();assert.equal(b.sources.size,0);assert.equal(b.members.size,0);
 let allow;const delayed=ctx.createLiveBroker(()=>new Promise(r=>allow=r),async s=>calls.push(['stop delayed',s]),1);
 let pending=delayed.acquire(a,'x',1);await Promise.resolve();await Promise.resolve();let release=delayed.release(a);while(!allow)await Promise.resolve();allow();await pending;await release;assert.equal(delayed.sources.size,0);
 let fail=true;const guarded=ctx.createLiveBroker(async()=>{},async()=>{if(fail)throw Error('stop failed')},1);
 await guarded.acquire(a,'x',1);await assert.rejects(guarded.release(a),/stop failed/);await assert.rejects(guarded.acquire(w,'y',1),/лимит/);fail=false;await guarded.drain();assert.equal(guarded.sources.size,0);
 const owner=vm.createContext({mode:'archive',wallAudio:null,audioID:1,neighborTimer:0,clearTimeout(){},cancelManualCache(){calls.push('cancel cache')},haltArchive(){calls.push('halt main')},invalidateOldest(){},mute(){calls.push('mute')},wallUpdateClock(){}});
 vm.runInContext(section('var archiveOwner=null;','function wallInitArchive(')+'\n'+section('function wallStopArchive(','async function wallLoadIndex('),owner);
 const first={clips:new Map([['x',{controller:{abort(){calls.push('abort first')}}}]]),epoch:0,displayed:12,position:13,playing:true,preview:false,mode:'archive',archiveStatus:{}},second={...first,clips:new Map(),archiveStatus:{}};
 owner.claimWallArchive(first);assert.equal(owner.archiveOwner,first);assert.ok(calls.includes('halt main'));
 owner.claimWallArchive(second);assert.equal(owner.archiveOwner,second);assert.equal(first.playing,false);assert.equal(first.position,12);assert.ok(calls.includes('abort first'));
 owner.claimMainArchive();assert.equal(owner.archiveOwner,'main');assert.equal(second.playing,false);
 console.log('Shared live slots and archive ownership regression PASS')
})().catch(e=>{console.error(e);process.exitCode=1});
