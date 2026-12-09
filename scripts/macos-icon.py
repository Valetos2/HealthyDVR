#!/usr/bin/env python3
"""Same logical 16x16 icon as source/make_icon.py, PNG iconset for iconutil."""
from pathlib import Path
import struct
import zlib
import sys
out = Path(sys.argv[1])
out.mkdir(parents=True, exist_ok=True)
def color(x, y):
    if not (3 <= x <= 12 and 1 <= y <= 14): return (32,38,46,255)
    if x in (3,12) or y in (1,5,14): return (0,100,0,255)
    if 10 <= y <= 12: return (144,147,150,255)
    return (32,38,46,255)
def chunk(tag, data):
    return struct.pack('>I',len(data))+tag+data+struct.pack('>I',zlib.crc32(tag+data)&0xffffffff)
def png(n):
    rows=b''.join(b'\0'+b''.join(bytes(color(x*16//n,y*16//n)) for x in range(n)) for y in range(n))
    return b'\x89PNG\r\n\x1a\n'+chunk(b'IHDR',struct.pack('>IIBBBBB',n,n,8,6,0,0,0))+chunk(b'IDAT',zlib.compress(rows,9))+chunk(b'IEND',b'')
for n in (16,32,128,256,512):
    for scale in (1,2):
        name=f'icon_{n}x{n}'+('@2x' if scale==2 else '')+'.png'
        (out/name).write_bytes(png(n*scale))
