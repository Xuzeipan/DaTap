package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Xuzeipan/DaTap/internal/ble"
	"github.com/Xuzeipan/DaTap/internal/platform"
)

func main() {
	duration := flag.Duration("duration", 10*time.Second, "how long to listen before exiting")
	testBLE := flag.Bool("ble", false, "also start macOS CoreBluetooth v2 peripheral advertising")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}

	fmt.Printf("Input permission: %v\n", platform.HasInputPermission())

	if *testBLE {
		p := ble.NewPeripheral(func(st ble.PeripheralState, errMsg string) {
			fmt.Printf("[BLE] state=%s err=%q\n", st, errMsg)
		})
		if err := p.Start(); err != nil {
			log.Printf("[BLE] start error: %v", err)
		} else {
			defer p.Stop()
			fmt.Printf("[BLE] advertising service UUID %s (localName=DaTap)\n", ble.ServiceUUID)
		}
	}

	hook, err := platform.StartHook(ctx)
	if err != nil {
		log.Fatalf("StartHook failed: %v", err)
	}
	defer hook.Close()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			fmt.Printf("Done. Final %s\n", hook.Stats())
			return
		case <-ticker.C:
			fmt.Printf("[stats] %s\n", hook.Stats())
		case ev, ok := <-hook.Events():
			if !ok {
				return
			}
			if ev.Kind != platform.EventMouseMove {
				fmt.Printf("[event] kind=%s key=%d btn=%d dx=%d dy=%d\n", ev.Kind, ev.KeyCode, ev.Button, ev.DX, ev.DY)
			}
		}
	}
}
