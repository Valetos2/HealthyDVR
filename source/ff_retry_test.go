package main
import("testing";"time";"context")
func TestFFRetryPolicy(t *testing.T){
 for _,n:=range []int{429,502,503,504}{if !ffRetryable(n){t.Fatal(n)}}
 for _,n:=range []int{400,401,403,404}{if ffRetryable(n){t.Fatal(n)}}
 if ffRetryDelay("100",0)!=30*time.Second||ffRetryDelay("",1)!=2*time.Second{t.Fatal("retry delay")}
 ctx,cancel:=context.WithCancel(context.Background());cancel();if ffWait(ctx,time.Hour)!=context.Canceled{t.Fatal("cancel")}
}
