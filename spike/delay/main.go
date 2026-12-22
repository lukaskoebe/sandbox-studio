// Command delay relays TCP and adds half of -rtt each way, as a network between two computers.
package main

import (
	"flag"
	"io"
	"log"
	"net"
	"time"
)

type chunk struct {
	at time.Time
	b  []byte
}

func pipe(dst, src net.Conn, d time.Duration) {
	q := make(chan chunk, 4096)
	go func() {
		defer close(q)
		for {
			b := make([]byte, 64<<10)
			n, err := src.Read(b)
			if n > 0 {
				q <- chunk{time.Now().Add(d), b[:n]}
			}
			if err != nil {
				return
			}
		}
	}()
	for c := range q {
		time.Sleep(time.Until(c.at))
		if _, err := dst.Write(c.b); err != nil {
			break
		}
	}
	_ = dst.Close()
	_, _ = io.Copy(io.Discard, src)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:2223", "")
	to := flag.String("to", "127.0.0.1:2222", "")
	rtt := flag.Duration("rtt", 20*time.Millisecond, "")
	flag.Parse()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	for {
		a, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		b, err := net.Dial("tcp", *to)
		if err != nil {
			log.Print(err)
			_ = a.Close()
			continue
		}
		go pipe(b, a, *rtt/2)
		go pipe(a, b, *rtt/2)
	}
}
