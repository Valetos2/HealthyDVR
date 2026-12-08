#!/usr/bin/env python3
"""Generate crisp two-color HealthyDVR icon and Windows AMD64 PE resources."""
from pathlib import Path
import struct as S
root=Path(__file__).resolve().parent
sizes=(16,32,48,64)
def dib(n):
    # Flat upright pack, grey fill, dark-green outline, lid and warning stripe.
    scale=n/16
    def px(x,y):
        x,y=int(x/scale),int(y/scale)
        if not (3<=x<=12 and 1<=y<=14): return (32,38,46,255)
        if x in (3,12) or y in (1,5,14): return (0,100,0,255)
        if 10<=y<=12: return (144,147,150,255)
        return (32,38,46,255)
    rgba=b''.join(bytes((b,g,r,a)) for y in range(n-1,-1,-1) for x in range(n) for r,g,b,a in (px(x,y),))
    stride=(n+31)//32*4
    mask=bytearray(stride*n)
    for y in range(n):
        for x in range(n):
            if px(x,n-1-y)[3]==0: mask[y*stride+x//8]|=128>>(x%8)
    return S.pack('<IiiHHIIiiII',40,n,n*2,1,32,0,len(rgba),0,0,0,0)+rgba+mask
images=[dib(n) for n in sizes]
ico=S.pack('<HHH',0,1,len(sizes));off=6+16*len(sizes)
for n,b in zip(sizes,images):
    ico+=S.pack('<BBBBHHII',n,n,0,0,1,32,len(b),off);off+=len(b)
(root/'healthydvr.ico').write_bytes(ico+b''.join(images))
group=S.pack('<HHH',0,1,len(sizes))+b''.join(S.pack('<BBBBHHIH',n,n,0,0,1,32,len(b),i+1) for i,(n,b) in enumerate(zip(sizes,images)))
# PE resource tree with RT_ICON and RT_GROUP_ICON. RVA fields are COFF relocations.
data=bytearray(); rel=[]; blobs=[]
def reserve(n):
    o=len(data);data.extend(bytes(n));return o
def u32(o,v): S.pack_into('<I',data,o,v)
def directory(items):
    o=reserve(16+8*len(items));S.pack_into('<H',data,o+14,len(items))
    for i,(key,value) in enumerate(items):
        u32(o+16+i*8,key);u32(o+20+i*8,value)
    return o
def node(items):
    o=directory([(k,0) for k,_ in items])
    for i,(k,v) in enumerate(items):
        if isinstance(v,list): dest=node(v)|0x80000000
        else:
            dest=reserve(16);blobs.append((dest,v))
        u32(o+20+i*8,dest)
    return o
node([(3,[(i+1,[(1033,b)]) for i,b in enumerate(images)]),(14,[(1,[(1033,group)])])])
for o,b in blobs:
    while len(data)%4:data.append(0)
    u32(o,len(data));u32(o+4,len(b));rel.append(o);data.extend(b)
# COFF file: one section, one section symbol, AMD64 ADDR32NB relocations.
raw=60;rp=raw+len(data);sp=rp+10*len(rel)
header=S.pack('<HHIIIHH',0x8664,1,0,sp,1,0,0)
section=S.pack('<8sIIIIIIHHI',b'.rsrc\0\0\0',0,0,len(data),raw,rp,0,len(rel),0,0x40300040)
relocs=b''.join(S.pack('<IIH',o,0,3) for o in rel)
symbol=S.pack('<8sIhHBB',b'.rsrc\0\0\0',0,1,0,3,0)
(root/'icon_windows_amd64.syso').write_bytes(header+section+data+relocs+symbol+S.pack('<I',4))
