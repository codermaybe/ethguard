// Live receipts and status: go run ./examples/subscription -rpc-a wss://rpc-a -rpc-b wss://rpc-b
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/ethereum/go-ethereum/core/types"
)

func main() {
	a := flag.String("rpc-a", "", "first WSS/IPC endpoint")
	b := flag.String("rpc-b", "", "second independent WSS/IPC endpoint")
	flag.Parse()
	if err := run(*a, *b); err != nil {
		log.Print(err)
	}
}

func run(a, b string) error {
	client, err := ethadapter.Open(ethguard.Config{Endpoints: []string{a, b}, Logger: slog.Default()})
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	receipts := make(chan []*types.Receipt, 16)
	setup, cancelSetup := context.WithTimeout(ctx, 10*time.Second)
	// nil selects ALL live receipts, with full block verification cost. It
	// does not replay history. Supply transaction hashes to narrow delivery.
	stream, err := client.SubscribeTransactionReceipts(setup, nil, receipts)
	cancelSetup()
	if err != nil {
		return err
	}
	defer stream.Unsubscribe()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case batch := <-receipts:
			fmt.Printf("received %d receipts\n", len(batch))
		case <-ticker.C:
			fmt.Printf("status: %+v\n", client.Status())
		case err := <-stream.Err():
			if errors.Is(err, ethguard.ErrReorgDetected) {
				// Undo/rescan application state before establishing a new
				// stream. Indexers can use Core's atomic retraction events.
				return fmt.Errorf("reorg requires application rollback and rescan: %w", err)
			}
			return err
		}
	}
}
