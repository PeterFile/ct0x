package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
)

var identity, traceAddress string

func main() {
	mode := "unexpected"
	if slices.Contains(os.Args[1:], "app-server") {
		mode = "app-server"
	} else if slices.Contains(os.Args[1:], "--version") {
		mode = "--version"
	}
	trace, err := net.Dial("udp4", traceAddress)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintf(trace, "%s %s", identity, mode)
	trace.Close()
	if mode == "--version" {
		if err := os.Rename(os.Args[0]+".swap", os.Args[0]); err != nil && !os.IsNotExist(err) {
			os.Exit(2)
		}
		fmt.Println("codex-cli 0.173.0")
		return
	}
	if mode != "app-server" {
		os.Exit(2)
	}
	results := map[string]string{
		"initialize":   `{"userAgent":"standalone-fixture"}`,
		"account/read": `{"requiresOpenaiAuth":false}`,
		"thread/list":  `{"data":[]}`,
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var request struct {
			ID     int
			Method string
		}
		if json.Unmarshal(scan.Bytes(), &request) != nil {
			os.Exit(2)
		}
		if result, ok := results[request.Method]; ok {
			fmt.Printf("{\"id\":%d,\"result\":%s}\n", request.ID, result)
		} else if request.ID != 0 {
			fmt.Printf("{\"id\":%d,\"error\":{\"code\":-32601,\"message\":\"unsupported fixture method\"}}\n", request.ID)
		}
	}
}
