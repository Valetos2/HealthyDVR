package main
import("encoding/json";"fmt";"net";"net/http";"net/url";"strings";"time")
type connectionHistory struct{
 Address string `json:"address"`
 User string `json:"user"`
 Vendor string `json:"vendor"`
 SDKPort int `json:"sdkPort,omitempty"`
 Last int64 `json:"last"`
}
func historyEntry(o Options)(connectionHistory,error){
 u,e:=baseURL(o.Address);if e!=nil{return connectionHistory{},e}
 host:=strings.ToLower(u.Hostname());port:=u.Port()
 if port!=""&&port!="80"{host=net.JoinHostPort(host,port)}else if strings.Contains(host,":"){host="["+host+"]"}
 u=&url.URL{Scheme:"http",Host:host}
 vendor:=o.Vendor;if vendor==""{vendor="hikvision"};sdkPort:=0
 if nativeTransport(o){vendor="hiknative";sdkPort=nativePort(o)}
 if vendor!="hikvision"&&vendor!="hiknative"&&vendor!="dahua"{return connectionHistory{},fmt.Errorf("invalid vendor")}
 if len(o.User)>256||o.User==""||strings.ContainsAny(o.User,"\r\n\x00")||len(u.String())>1024{return connectionHistory{},fmt.Errorf("invalid connection history")}
 return connectionHistory{Address:u.String(),User:o.User,Vendor:vendor,SDKPort:sdkPort,Last:time.Now().Unix()},nil
}
func sameHistory(a,b connectionHistory)bool{return a.Address==b.Address&&a.User==b.User&&a.Vendor==b.Vendor&&a.SDKPort==b.SDKPort}
func(s *settingsStore)rememberConnection(o Options)error{
 h,e:=historyEntry(o);if e!=nil{return e};s.mu.Lock();defer s.mu.Unlock()
 p:=s.value;p.History=[]connectionHistory{h}
 for _,old:=range s.value.History{if !sameHistory(h,old)&&len(p.History)<50{p.History=append(p.History,old)}}
 return s.writeLocked(p)
}
func(a *app)rememberConnection(o Options,l *logger){if a.settings!=nil{if e:=a.settings.rememberConnection(o);e!=nil{l.add("WARN","settings.history","could not save connection history")}}}
func(a *app)serveHistory(w http.ResponseWriter,r *http.Request){
 if a.settings==nil{http.Error(w,"Settings unavailable",500);return}
 s:=a.settings
 if r.Method==http.MethodPost{
  var h connectionHistory;if json.NewDecoder(http.MaxBytesReader(w,r.Body,4096)).Decode(&h)!=nil{http.Error(w,"Bad request",400);return}
  s.mu.Lock();p:=s.value;p.History=[]connectionHistory{}
  for _,v:=range s.value.History{if !sameHistory(v,h){p.History=append(p.History,v)}}
  e:=s.writeLocked(p);s.mu.Unlock();if e!=nil{_ =json.NewEncoder(w).Encode(map[string]string{"error":"Не удалось сохранить историю"});return}
 }else if r.Method!=http.MethodGet{http.Error(w,"Method",405);return}
 _=json.NewEncoder(w).Encode(map[string]any{"history":s.get().History})
}
func validRotation(v int)bool{return v==0||v==90||v==-90||v==180}
type wallProfile struct{
 ID int `json:"id"`
 Channels []int `json:"channels"`
 Rotations map[int]int `json:"rotations,omitempty"`
 Aspects map[int]string `json:"aspects,omitempty"`
 Streams map[int]string `json:"streams,omitempty"`
 Mode string `json:"mode,omitempty"`
 Day string `json:"day,omitempty"`
 Position int `json:"position,omitempty"`
 Speed float64 `json:"speed,omitempty"`
}
func cloneWallProfiles(src map[string][]wallProfile)map[string][]wallProfile{
 out:=map[string][]wallProfile{}
 for k,v:=range src{b,_:=json.Marshal(v);var cp []wallProfile;_ =json.Unmarshal(b,&cp);out[k]=cp}
 return out
}
func validateWallProfiles(src map[string][]wallProfile)error{
 if len(src)>128{return fmt.Errorf("too many wall profile devices")}
 for k,ps:=range src{
  if len(k)>1024||len(ps)>8{return fmt.Errorf("invalid wall profiles")}
  seen:=map[int]bool{}
  for _,p:=range ps{
   if p.ID<1||p.ID>1000000||seen[p.ID]||len(p.Channels)>32||len(p.Rotations)>32||len(p.Aspects)>32||len(p.Streams)>32{return fmt.Errorf("invalid wall profile")}
   seen[p.ID]=true
   if p.Mode!=""&&p.Mode!="live"&&p.Mode!="archive"{return fmt.Errorf("invalid wall mode")}
   if p.Day!=""{if _,e:=time.Parse("2006-01-02",p.Day);e!=nil{return fmt.Errorf("invalid wall date")}}
   if p.Position<0||p.Position>=86400{return fmt.Errorf("invalid wall position")}
   switch p.Speed{case 0,-1,-.5,-.25,.25,.5,1,2,4,8:default:return fmt.Errorf("invalid wall speed")}
   for ch,v:=range p.Streams{if ch<1||ch>1024||(v!="main"&&v!="sub"){return fmt.Errorf("invalid wall stream")}}
   for _,ch:=range p.Channels{if ch<1||ch>1024{return fmt.Errorf("invalid wall channel")}}
   for ch,v:=range p.Rotations{if ch<1||ch>1024||!validRotation(v){return fmt.Errorf("invalid wall rotation")}}
   for ch,v:=range p.Aspects{if ch<1||ch>1024||!validAspect(v){return fmt.Errorf("invalid wall aspect")}}
  }
 }
 return nil
}
