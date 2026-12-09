#!/usr/bin/env python3
"""Launch the actual macOS executable, no browser/recorder, isolated HOME."""
import json, os, pathlib, subprocess, sys, tempfile, time, urllib.request
exe=pathlib.Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory(prefix='healthydvr-smoke-') as home:
    home=pathlib.Path(home)
    env={**os.environ,'HOME':str(home),'BRIDGE_NO_BROWSER':'1'}
    proc=subprocess.Popen([str(exe)],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
    try:
        tokenfile=home/'Library/Caches/HealthyDVR/instance.json'
        root=home/'Library/Application Support/HealthyDVR'
        url='http://127.0.0.1:47683'
        for i in range(80):
            if proc.poll() is not None: raise RuntimeError('application exited during launch')
            try:
                token=json.loads(tokenfile.read_text())['Token']
                def api(path,body=None):
                    r=urllib.request.Request(url+path, data=None if body is None else json.dumps(body).encode(),headers={'X-Bridge-Key':token,'Content-Type':'application/json'})
                    with urllib.request.urlopen(r, timeout=6) as q:
                        return json.load(q)
                s=api('/status')
                break
            except (OSError,ValueError,KeyError):
                time.sleep(.15)
        else: raise RuntimeError('local API did not start')
        assert root.is_dir()
        assert s['stats']['FFmpeg'], 'FFmpeg was not found'
        with urllib.request.urlopen(url+'/?key='+token,timeout=5) as q:
            html=q.read().decode()
        assert "isMac='darwin'==='darwin'" in html and '__TOKEN__' not in html
        prefs=api('/settings')
        assert prefs['decoder']=='cpu' and not prefs['logging']
        prefs['decoder']='d3d11va';prefs['ffCheckOnStart']=True
        saved=api('/settings',prefs)
        assert saved['decoder']=='cpu' and not saved['ffCheckOnStart']
        assert (root/'settings.json').is_file()
        assert api('/ffmpeg')['installed'].startswith('ffmpeg version')
        assert 'error' in api('/ffmpeg',{'Action':'install'})
        assert 'error' in api('/hik-sdk')
        assert not (root/'logs').exists()
        api('/quit',{})
        assert proc.wait(timeout=20)==0
        print('macOS ARM64 startup / local API / FFmpeg / CPU / preferences / shutdown PASS')
    finally:
        if proc.poll() is None:
            proc.terminate()
            try: proc.wait(timeout=5)
            except subprocess.TimeoutExpired: proc.kill();proc.wait()
        stdout,stderr=proc.communicate()
        if stderr: print(stderr.decode(errors='replace'),file=sys.stderr)
