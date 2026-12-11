package main
import "testing"
func TestIndependentWallProfile(t *testing.T){
 s:=loadSettings(t.TempDir());p:=s.get()
 p.WallProfiles=map[string][]wallProfile{"d":{{ID:1,Channels:[]int{1,2},Mode:"archive",Day:"2026-12-11",Position:456,Speed:-.5,Streams:map[int]string{1:"sub"}}}}
 if e:=s.set(p);e!=nil{t.Fatal(e)}
 q:=s.get().WallProfiles["d"][0];if q.Mode!="archive"||q.Position!=456||q.Speed!=-.5||q.Streams[1]!="sub"{t.Fatal(q)}
 p=s.get();p.WallProfiles["d"][0].Position=86400;if s.set(p)==nil{t.Fatal("accepted invalid wall time")}
 p=s.get();p.WallProfiles["d"][0].Mode="other";if s.set(p)==nil{t.Fatal("accepted invalid wall mode")}
}
