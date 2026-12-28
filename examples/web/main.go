// Command web serves the order calculator and the PHP showcase on loopback.
// Each uses a separate bounded VM pool with a fixed set of bindings.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	port := flag.Int("port", 8080, "loopback TCP port (0 selects a free port)")
	size := flag.Int("pool", 4, "VM slots per pool (1..64)")
	queue := flag.Int("queue", 16, "maximum waiting requests per pool (0..1024)")
	flag.Parse()
	if *port < 0 || *port > 65535 || *size < 1 || *size > 64 || *queue < 0 || *queue > 1024 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*port, *size, *queue); err != nil {
		log.Fatal(err)
	}
}

func run(port, size, queue int) error {
	app, err := newApp(size, queue)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	fmt.Printf("go-php   http://%s/   pool=%d queue=%d\n", ln.Addr(), size, queue)
	return serve(ctx, ln, app)
}

func serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	server := &http.Server{
		Handler: h, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(ln) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	drain, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := server.Shutdown(drain); err != nil {
		_ = server.Close()
		return err
	}
	if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
