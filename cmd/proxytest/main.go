package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"

	"github.com/Escapedurance/reversetether/internal/proxy"
)

func main() {
	p := proxy.New(nil)
	if err := p.ListenHTTP("127.0.0.1:19998"); err != nil {
		fmt.Println("listen err:", err)
		return
	}
	defer p.Close()
	fmt.Println("proxy at", p.HTTPAddr())

	client := &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) {
		return url.Parse("http://127.0.0.1:19998")
	}}}
	resp, err := client.Get(os.Args[1])
	if err != nil {
		fmt.Println("ERR:", err)
		return
	}
	defer resp.Body.Close()
	fmt.Println("status:", resp.StatusCode)
}
