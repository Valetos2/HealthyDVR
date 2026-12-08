package main

import (
	"io"
	"regexp"
	"strconv"
)

type pictureInfo struct{ Width, Height, SARNum, SARDen int }

var picturePattern = regexp.MustCompile(`\bsar:(\d+)/(\d+)\s+s:(\d+)x(\d+)`)

func parsePictureInfo(line string) (v pictureInfo, ok bool) {
	m := picturePattern.FindStringSubmatch(line)
	if m == nil {
		return v, false
	}
	v.SARNum, _ = strconv.Atoi(m[1])
	v.SARDen, _ = strconv.Atoi(m[2])
	v.Width, _ = strconv.Atoi(m[3])
	v.Height, _ = strconv.Atoi(m[4])
	return v, v.Width > 0 && v.Height > 0
}
func aspectRatio(mode string) (string, bool) {
	switch mode {
	case "1:1", "5:4", "4:3", "5:3", "16:9":
		return mode, true
	}
	return "", false
}
func validAspect(mode string) bool {
	_, ok := aspectRatio(mode)
	return ok || mode == "auto" || mode == "fill"
}

type archiveMeter struct {
	r io.Reader
	a *app
}

func (m *archiveMeter) Read(b []byte) (int, error) {
	n, e := m.r.Read(b)
	if n > 0 {
		m.a.archiveBytes.Add(uint64(n))
	}
	return n, e
}
