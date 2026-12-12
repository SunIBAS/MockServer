// demo-upstream：演示用上游服务，监听 127.0.0.1:3000。
// 任何路径都返回 JSON，其中 call 是该进程收到的请求总数——
// 缓存命中时 call 不再增长，可直观验证 MISS → HIT。
package main

import (
	"fmt"
	"log"
	"net/http"
	"sync/atomic"
)

func main() {
	var n int64
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		call := atomic.AddInt64(&n, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"upstream":"demo","path":%q,"query":%q,"call":%d}`,
			r.URL.Path, r.URL.RawQuery, call)
	})
	log.Println("demo upstream listening on http://127.0.0.1:3000")
	log.Fatal(http.ListenAndServe("127.0.0.1:3000", mux))
}
