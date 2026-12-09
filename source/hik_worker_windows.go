//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

type hikNativeFrame struct {
	b     []byte
	w, h  int
	stamp uint32
	abs   int64 // recorder wall-clock, unix ms as if UTC; 0 = unknown
}

// PlayCtrl.h PLAYM4_SYSTEM_TIME: absolute time carried in the Hikvision stream.
type hikSystemTime struct{ Year, Month, Day, Hour, Minute, Second, Ms uint32 }

func (t hikSystemTime) unixMs() int64 {
	if t.Year < 2000 || t.Year > 2100 || t.Month < 1 || t.Month > 12 || t.Day < 1 || t.Day > 31 || t.Hour > 23 || t.Minute > 59 || t.Second > 60 || t.Ms > 999 {
		return 0
	}
	return time.Date(int(t.Year), time.Month(t.Month), int(t.Day), int(t.Hour), int(t.Minute), int(t.Second), int(t.Ms)*int(time.Millisecond), time.UTC).UnixMilli()
}

type hikNativeAudio struct {
	b     []byte
	stamp uint32
}
type hikNative struct {
	archive          bool
	stream           bool
	rate             float64
	sysTime          hikSystemTime
	audio            chan hikNativeAudio
	closing          chan struct{}
	ended            atomic.Bool
	lastDecoded      atomic.Int64
	audioUnsupported atomic.Int32
	audioRate        atomic.Int32
	audioChannels    atomic.Int32
	audioDrops       atomic.Uint64
	hc, play         *syscall.LazyDLL
	key              [17]byte
	port             int32
	opened, playing  bool
	mu               sync.Mutex
	frames           chan hikNativeFrame
	failed           chan string
	lastFrame        atomic.Int64
	interval         int64
	dataCount        atomic.Uint64
	dropCount        atomic.Uint64
	unsupported      atomic.Int32
}

func hikPtr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }
func (s *hikNative) p(name string, args ...uintptr) uintptr {
	v, _, _ := s.play.NewProc(name).Call(args...)
	return v
}
func (s *hikNative) n(name string, args ...uintptr) uintptr {
	v, _, _ := s.hc.NewProc(name).Call(args...)
	return v
}
func (s *hikNative) perr(op string) string {
	return fmt.Sprintf("%s error=%d", op, s.p("PlayM4_GetLastError", uintptr(s.port)))
}
func (s *hikNative) nerr(op string) string {
	return fmt.Sprintf("%s error=%d", op, s.n("NET_DVR_GetLastError"))
}
func hikSay(s string) { fmt.Fprintln(os.Stderr, "HIKSDK:"+s) }
func (s *hikNative) abort(msg string) {
	select {
	case s.failed <- msg:
	default:
	}
}
func (s *hikNative) decoded(port, buf, n, info, r1, r2 uintptr) uintptr {
	if buf == 0 || info == 0 {
		return 0
	}
	f := *(*hikFrameInfo)(unsafe.Pointer(info))
	if f.Type != 3 {
		if f.Type == 100 || f.Type == 101 {
			if n > 0 && n <= 65536 {
				rate := f.Rate
				if rate < 8000 {
					rate = s.audioRate.Load()
				}
				b := []byte(nil)
				if s.audioChannels.Load() <= 1 {
					b = hikPCM(unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(n)), f.Type, rate)
				}
				if len(b) > 0 {
					s.lastDecoded.Store(time.Now().UnixNano())
					a := hikNativeAudio{b, uint32(f.Stamp)}
					if s.archive && !s.stream {
						select {
						case s.audio <- a:
						case <-s.closing:
						case <-time.After(2 * time.Second):
							s.abort("archive_audio_queue_full")
						}
					} else {
						select {
						case s.audio <- a:
						default:
							s.audioDrops.Add(1)
						}
					}
				} else {
					s.audioUnsupported.Store(f.Rate)
				}
			}
		} else {
			s.unsupported.Store(f.Type)
		}
		return 0
	}
	w, h := int(f.Width), int(f.Height)
	if w < 2 || h < 2 || w > 8192 || h > 8192 || w%2 != 0 || h%2 != 0 || n != uintptr(w*h*3/2) {
		return 0
	}
	now := time.Now().UnixNano()
	s.lastDecoded.Store(now)
	paced := !s.archive || s.stream
	old := s.lastFrame.Load()
	if paced && (now-old < s.interval || !s.lastFrame.CompareAndSwap(old, now)) {
		return 0
	}
	if paced && len(s.frames) == cap(s.frames) {
		return 0
	}
	var abs int64
	if s.stream {
		s.sysTime = hikSystemTime{}
		if s.p("PlayM4_GetSystemTime", port, hikPtr(&s.sysTime)) != 0 {
			abs = s.sysTime.unixMs()
		}
	}
	b := append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(n))...)
	fout := hikNativeFrame{b, w, h, uint32(f.Stamp), abs}
	if !paced {
		select {
		case s.frames <- fout:
		case <-s.closing:
		case <-time.After(2 * time.Second):
			s.abort("archive_frame_queue_full")
		}
	} else {
		select {
		case s.frames <- fout:
		default:
		}
	}
	return 0
}
func (s *hikNative) receive(handle, typ, buf, n, user uintptr) uintptr {
	if s.archive && typ == 12 {
		s.ended.Store(true)
		return 0
	}
	if buf == 0 || n == 0 || n > 32<<20 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if typ == 1 {
		if n >= 24 {
			b := unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(n))
			if string(b[:4]) == "HKMI" || binary.LittleEndian.Uint32(b[:4]) == 0x484B4D49 {
				s.audioChannels.Store(int32(b[14]))
				s.audioRate.Store(int32(binary.LittleEndian.Uint32(b[16:20])))
			}
		}

		if s.opened || s.port >= 0 {
			return 0
		}
		if s.p("PlayM4_GetPort", hikPtr(&s.port)) == 0 {
			s.abort(s.perr("PlayM4_GetPort"))
			return 0
		}
		p := uintptr(s.port)
		if s.p("PlayM4_SetSecretKey", p, 1, hikPtr(&s.key[0]), 128) == 0 {
			s.abort(s.perr("PlayM4_SetSecretKey"))
			return 0
		}
		mode := uintptr(0)
		if s.archive {
			mode = 1
		}
		if s.p("PlayM4_SetStreamOpenMode", p, mode) == 0 {
			s.abort(s.perr("PlayM4_SetStreamOpenMode"))
			return 0
		}
		bufferSize := uintptr(2 * 1024 * 1024)
		if s.archive {
			bufferSize = 8 * 1024 * 1024
		}
		if s.p("PlayM4_OpenStream", p, buf, n, bufferSize) == 0 {
			s.abort(s.perr("PlayM4_OpenStream"))
			return 0
		}
		s.opened = true
		if s.p("PlayM4_SetDecCallBack", p, syscall.NewCallback(s.decoded)) == 0 {
			s.abort(s.perr("PlayM4_SetDecCallBack"))
			return 0
		}
		if s.p("PlayM4_Play", p, 0) == 0 {
			s.abort(s.perr("PlayM4_Play"))
			return 0
		}
		s.playing = true
		hikSay("PlayM4_started key_set=1")
		if s.stream {
			fast, slow := 0, 0
			for r := s.rate; r >= 2 && fast < 4; r /= 2 {
				fast++
			}
			for r := s.rate; r > 0 && r <= .5 && slow < 4; r *= 2 {
				slow++
			}
			for i := 0; i < fast; i++ {
				s.p("PlayM4_Fast", p)
			}
			for i := 0; i < slow; i++ {
				s.p("PlayM4_Slow", p)
			}
			hikSay(fmt.Sprintf("archive_stream_speed fast=%d slow=%d", fast, slow))
		}
	} else if (typ == 2 || (s.archive && typ == 3)) && s.playing {
		s.dataCount.Add(uint64(n))
		if s.p("PlayM4_InputData", uintptr(s.port), buf, n) == 0 {
			if !s.archive {
				s.dropCount.Add(1)
				return 0
			}
			// Continuous playback: the decoder drains the buffer at the play rate,
			// so a full buffer is normal backpressure, not an error.
			for retry := 0; retry < 200 || s.stream; retry++ {
				select {
				case <-s.closing:
					return 0
				case <-time.After(10 * time.Millisecond):
				}
				if s.p("PlayM4_InputData", uintptr(s.port), buf, n) != 0 {
					return 0
				}
			}
			s.dropCount.Add(1)
			s.abort("archive_input_buffer_full")
		}
	}
	return 0
}
func hikWorker(root string) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var r hikRequest
	decoder := json.NewDecoder(os.Stdin)
	if decoder.Decode(&r) != nil || r.Key == "" || validateEncryptionKey(r.Key) != nil || r.Channel < 1 || r.Channel > 32 {
		hikSay("invalid_worker_request")
		return 2
	}
	var archiveMedia *os.File
	if r.Archive {
		var err error
		archiveMedia, err = hikArchiveMediaWriter()
		if err != nil {
			hikSay("archive_media_handle_invalid")
			return 2
		}
		defer archiveMedia.Close()
		hikSay("archive_private_media_pipe_ready")
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(done) }()
	dir := filepath.Join(root, "sdk")
	if !filepath.IsAbs(dir) || len(dir) > 240 {
		hikSay("sdk_path_invalid")
		return 2
	}
	var pinned runtime.Pinner
	defer pinned.Unpin()
	path, e := syscall.UTF16PtrFromString(dir)
	if e != nil {
		return 2
	}
	pinned.Pin(path)
	k := syscall.NewLazyDLL("kernel32.dll").NewProc("SetDllDirectoryW")
	if v, _, _ := k.Call(hikPtr(path)); v == 0 {
		hikSay("SetDllDirectory_failed")
		return 2
	}
	frameQueue := 1
	if r.Archive && !r.Stream {
		frameQueue = 8
	} else if r.Stream {
		frameQueue = 2
	}
	if r.Stream && !r.Archive {
		hikSay("invalid_worker_request")
		return 2
	}
	s := &hikNative{archive: r.Archive, stream: r.Stream, rate: r.Rate, audio: make(chan hikNativeAudio, 64), closing: make(chan struct{}), hc: syscall.NewLazyDLL(filepath.Join(dir, "HCNetSDK.dll")), play: syscall.NewLazyDLL(filepath.Join(dir, "PlayCtrl.dll")), port: -1, frames: make(chan hikNativeFrame, frameQueue), failed: make(chan string, 1)}
	if r.PreviewWidth < 320 || r.PreviewWidth > 1280 {
		r.PreviewWidth = 960
	}
	if r.FPSLimit && (!r.Archive || r.Stream) {
		s.interval = int64(100 * time.Millisecond)
	}
	pinned.Pin(&s.key[0])
	pinned.Pin(&s.port)
	pinned.Pin(&s.sysTime)
	copy(s.key[:], r.Key)
	r.Key = ""
	defer clear(s.key[:])
	if s.hc.Load() != nil {
		hikSay("HCNetSDK_load_failed")
		return 2
	}
	if s.play.Load() != nil {
		hikSay("PlayCtrl_load_failed")
		return 2
	}
	for _, n := range []string{"NET_DVR_Init", "NET_DVR_Cleanup", "NET_DVR_GetLastError", "NET_DVR_GetSDKVersion", "NET_DVR_SetConnectTime", "NET_DVR_SetReconnect", "NET_DVR_Login_V30", "NET_DVR_Logout", "NET_DVR_SetSDKSecretKey", "NET_DVR_RealPlay_V40", "NET_DVR_StopRealPlay", "NET_DVR_SetSDKInitCfg", "NET_DVR_PlayBackByTime_V40", "NET_DVR_SetPlayDataCallBack_V40", "NET_DVR_PlayBackControl_V40", "NET_DVR_StopPlayBack"} {
		if s.hc.NewProc(n).Find() != nil {
			hikSay(n + " missing")
			return 2
		}
	}
	for _, n := range []string{"PlayM4_GetSystemTime", "PlayM4_Fast", "PlayM4_Slow", "PlayM4_GetPort", "PlayM4_FreePort", "PlayM4_SetSecretKey", "PlayM4_SetStreamOpenMode", "PlayM4_OpenStream", "PlayM4_SetDecCallBack", "PlayM4_Play", "PlayM4_InputData", "PlayM4_GetLastError", "PlayM4_Stop", "PlayM4_CloseStream", "PlayM4_GetSourceBufferRemain"} {
		if s.play.NewProc(n).Find() != nil {
			hikSay(n + " missing")
			return 2
		}
	}
	// Native SDK path, using exact header sizes; no device settings are changed.
	var cfg [384]byte
	copy(cfg[:256], dir+string(os.PathSeparator))
	pinned.Pin(&cfg[0])
	if s.n("NET_DVR_SetSDKInitCfg", 2, hikPtr(&cfg[0])) == 0 {
		hikSay(s.nerr("NET_DVR_SetSDKInitCfg"))
	}
	if s.n("NET_DVR_Init") == 0 {
		hikSay(s.nerr("NET_DVR_Init"))
		return 2
	}
	defer s.n("NET_DVR_Cleanup")
	hikSay(fmt.Sprintf("NET_DVR_Init version=%d", s.n("NET_DVR_GetSDKVersion")))
	s.n("NET_DVR_SetConnectTime", 5000, 1)
	s.n("NET_DVR_SetReconnect", 10000, 0)
	host, e := syscall.BytePtrFromString(r.Host)
	if e != nil {
		return 2
	}
	user, e := syscall.BytePtrFromString(r.User)
	if e != nil {
		return 2
	}
	password, e := syscall.BytePtrFromString(r.Password)
	if e != nil {
		return 2
	}
	r.Password = ""
	var info hikDeviceInfo
	pinned.Pin(host)
	pinned.Pin(user)
	pinned.Pin(password)
	pinned.Pin(&info)
	id := s.n("NET_DVR_Login_V30", hikPtr(host), 8000, hikPtr(user), hikPtr(password), hikPtr(&info))
	runtime.KeepAlive(host)
	runtime.KeepAlive(user)
	runtime.KeepAlive(password)

	if int32(id) < 0 {
		hikSay(s.nerr("NET_DVR_Login_V30"))
		return 3
	}
	defer s.n("NET_DVR_Logout", id)
	count := int(info.IPLow) + int(info.IPHigh)*256
	first := int(info.StartDigital)
	if first < 1 || count < r.Channel {
		hikSay(fmt.Sprintf("digital_channel_map_invalid first=%d count=%d", first, count))
		return 3
	}
	ch := first + r.Channel - 1
	hikSay(fmt.Sprintf("NET_DVR_Login_V30 ok first=%d count=%d channel=%d", first, count, ch))
	if s.n("NET_DVR_SetSDKSecretKey", id, hikPtr(&s.key[0])) == 0 {
		hikSay(s.nerr("NET_DVR_SetSDKSecretKey"))
	} else {
		hikSay("NET_DVR_SetSDKSecretKey ok")
	}
	// The original live path remains unchanged; archive uses the vendor V40 playback API.
	var handle uintptr = ^uintptr(0)
	defer func() {
		close(s.closing)
		if int32(handle) >= 0 {
			if r.Archive {
				s.n("NET_DVR_StopPlayBack", handle)
			} else {
				s.n("NET_DVR_StopRealPlay", handle)
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.playing {
			s.p("PlayM4_Stop", uintptr(s.port))
		}
		if s.opened {
			s.p("PlayM4_CloseStream", uintptr(s.port))
		}
		if s.port >= 0 {
			s.p("PlayM4_FreePort", uintptr(s.port))
		}
	}()
	realcb := syscall.NewCallback(s.receive)
	if r.Archive {
		from, e := time.Parse(time.RFC3339, r.From)
		to, e2 := time.Parse(time.RFC3339, r.To)
		limit := 5 * time.Minute
		if r.Stream {
			limit = 25 * time.Hour
		}
		if e != nil || e2 != nil || !to.After(from) || to.Sub(from) > limit {
			hikSay("invalid_archive_interval")
			return 2
		}
		start, e := hikTime(from)
		end, e2 := hikTime(to)
		if e != nil || e2 != nil {
			hikSay("archive_timezone_failed")
			return 2
		}
		vod := hikVOD{Stream: hikStreamInfo{Channel: uint32(ch)}, From: start, To: end}
		vod.Size = uint32(unsafe.Sizeof(vod))
		vod.Stream.Size = uint32(unsafe.Sizeof(vod.Stream))
		pinned.Pin(&vod)
		hikSay(fmt.Sprintf("archive_request channel=%d from=%s to=%s", ch, start, end))
		handle = s.n("NET_DVR_PlayBackByTime_V40", id, hikPtr(&vod))
		if int32(handle) < 0 {
			hikSay(s.nerr("NET_DVR_PlayBackByTime_V40"))
			return 4
		}
		if s.n("NET_DVR_SetPlayDataCallBack_V40", handle, realcb, 0) == 0 {
			hikSay(s.nerr("NET_DVR_SetPlayDataCallBack_V40"))
			return 4
		}
		if s.n("NET_DVR_PlayBackControl_V40", handle, 1, 0, 0, 0, 0) == 0 {
			hikSay(s.nerr("NET_DVR_PLAYSTART"))
			return 4
		}
		hikSay("NET_DVR_PlayBackByTime_V40 ok")
	} else {
		pi := hikPreviewInfo{Channel: int32(ch), Blocked: 1, Reconnect: 2}
		if r.Sub {
			pi.Stream = 1
		}
		pinned.Pin(&pi)
		handle = s.n("NET_DVR_RealPlay_V40", id, hikPtr(&pi), realcb, 0)
		runtime.KeepAlive(&pi)
		if int32(handle) < 0 {
			hikSay(s.nerr("NET_DVR_RealPlay_V40"))
			return 4
		}
		hikSay("NET_DVR_RealPlay_V40 ok")
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	firstFrame := true
	started := time.Now()
	for {
		select {
		case <-done:
			return 0
		case msg := <-s.failed:
			hikSay(msg)
			return 5
		case f := <-s.frames:
			im, e := hikYV12(f.b, f.w, f.h)
			if e != nil {
				continue
			}
			if r.Archive {
				if r.Stream {
					im = hikPreviewScale(im, r.PreviewWidth)
					var t [8]byte
					binary.LittleEndian.PutUint64(t[:], uint64(f.abs))
					if hikWritePacket(archiveMedia, 'T', f.stamp, t[:]) != nil {
						return 5
					}
				} else if r.Preview {
					im = hikPreviewScale(im, 960)
				}
				var b bytes.Buffer
				if jpeg.Encode(&b, im, &jpeg.Options{Quality: 70}) != nil || hikWritePacket(archiveMedia, 'v', f.stamp, b.Bytes()) != nil {
					return 5
				}
			} else {
				im = hikPreviewScale(im, r.PreviewWidth)
				if jpeg.Encode(os.Stdout, im, &jpeg.Options{Quality: 70}) != nil {
					return 0
				}
			}
			if firstFrame {
				hikSay(fmt.Sprintf("decoded_frame width=%d height=%d", f.w, f.h))
				firstFrame = false
			}
		case a := <-s.audio:
			if r.Archive {
				if hikWritePacket(archiveMedia, 'a', a.stamp, a.b) != nil {
					return 5
				}
			} else {
				for len(a.b) > 0 {
					n := len(a.b)
					if n > 4096 {
						n = 4096
					}
					fmt.Fprintln(os.Stderr, "HIKAUDIO:"+base64.StdEncoding.EncodeToString(a.b[:n]))
					a.b = a.b[n:]
				}
			}
		case <-t.C:
			if r.Archive {
				var pos uint32
				var size uint32 = 4
				if s.n("NET_DVR_PlayBackControl_V40", handle, 13, 0, 0, hikPtr(&pos), hikPtr(&size)) != 0 {
					if pos == 100 {
						s.ended.Store(true)
					} else if pos == 200 {
						hikSay("archive_playback_error")
						return 5
					}
				}
				// Previously the worker waited for the parent timeout (55 s) when the
				// requested interval had no recording: ended was set, but no frame
				// ever arrived, so archive_complete was unreachable.
				if firstFrame && s.ended.Load() && time.Since(started) > 3*time.Second {
					hikSay(fmt.Sprintf("archive_no_data bytes=%d", s.dataCount.Load()))
					return 6
				}
				if firstFrame && time.Since(started) > 20*time.Second {
					hikSay(fmt.Sprintf("archive_no_frames_timeout bytes=%d", s.dataCount.Load()))
					return 6
				}
				if s.ended.Load() && !firstFrame && len(s.frames) == 0 && len(s.audio) == 0 && time.Since(time.Unix(0, s.lastDecoded.Load())) > 2*time.Second {
					hikSay("archive_complete")
					return 0
				}
			}
			if r.Stream && !firstFrame && time.Since(started)%(10*time.Second) >= time.Second {
				continue
			}
			hikSay(fmt.Sprintf("stream bytes=%d input_drops=%d other_frame_type=%d audio_rate_unsupported=%d audio_drops=%d", s.dataCount.Load(), s.dropCount.Load(), s.unsupported.Load(), s.audioUnsupported.Load(), s.audioDrops.Load()))
			if firstFrame {
				s.mu.Lock()
				if s.port >= 0 {
					hikSay(s.perr("PlayM4_decode_status"))
				}
				s.mu.Unlock()
			}
		}
	}
}
