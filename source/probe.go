package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// A connection check authenticates, enumerates channels, and logs out without
// creating a media connection or storing the credentials.
func (a *app) serveProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method", 405)
		return
	}
	var o Options
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&o) != nil {
		http.Error(w, "Bad request", 400)
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if strings.TrimSpace(o.Address) == "" || o.User == "" || o.Password == "" {
		reply(map[string]string{"error": "Введите адрес, логин и пароль"})
		return
	}
	u, e := baseURL(o.Address)
	if e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	l, e := a.newLogger("probe")
	if e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	defer l.close()
	c := client()
	defer c.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if o.Vendor == "dahua" {
		v, err := probeDahua(ctx, u, o, l)
		if err != nil { reply(map[string]string{"error":err.Error()}); return }
		a.rememberConnection(o,l)
		reply(v)
		return
	}
	if o.Vendor != "" && o.Vendor != "hikvision" { reply(map[string]string{"error":"Unknown recorder protocol"}); return }
	if nativeTransport(o){
		if runtime.GOOS!="windows"{reply(map[string]string{"error":"Hikvision Native SDK доступен только в Windows x64"});return}
		v,e:=nativeProbe(ctx,c,u,o,l);if e!=nil{l.add("WARN","hik.native.probe.error",e.Error());reply(map[string]string{"error":e.Error()});return}
		a.rememberConnection(o,l);reply(v);return
	}
	session, e := authenticate(ctx, c, u, o, l)
	o.Password = ""
	if e != nil {
		msg := e.Error()
		switch {
		case strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403") || strings.Contains(msg, "sessionLogin rejected") || strings.Contains(msg, "sessionLogin v2 rejected"):
			msg = "Авторизация отклонена. Проверьте логин, пароль и права пользователя: " + msg
		case strings.Contains(msg,"HTTP 404")||strings.Contains(msg,"notSupport"):
			msg="Интерфейс Hikvision ISAPI недоступен. Проверьте производителя и выбранный протокол (для Dahua выберите Dahua TEST): "+msg
		case strings.Contains(msg, "network error"):
			msg = "Регистратор недоступен. Проверьте адрес, порт и соединение: " + msg
		default:
			msg = "Проверка протокола не пройдена: " + msg
		}
		l.add("ERROR", "probe.failed", msg)
		reply(map[string]string{"error": msg})
		return
	}
	channels := fetchChannels(ctx, c, u, session, l)
	lc, cc := context.WithTimeout(context.Background(), 4*time.Second)
	defer cc()
	_, e = api(lc, c, u, "PUT", "/ISAPI/Security/sessionLogout", session, nil, l)
	result := map[string]any{"ok": true, "channels": channels,"sessionV2":strings.HasPrefix(session,"hik2:")}
	if e != nil {
		l.add("WARN", "probe.logout", e.Error())
		result["warning"] = fmt.Sprint("Не подтверждён выход из тестовой сессии")
	}
	a.rememberConnection(o,l)
	result["events"] = l.snapshot()
	reply(result)
}
