// Shared configuration and evidence: go run ./examples/migration -config config.yaml
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/ethereum/go-ethereum/common"
)

func main() {
	path := flag.String("config", "config/sample.yaml", "static provider configuration")
	flag.Parse()
	if err := run(*path); err != nil {
		log.Fatal(err)
	}
}

func run(path string) error {
	cfg, err := ethguard.LoadConfig(path)
	if err != nil {
		return err
	}
	cfg.Logger = slog.Default()
	client, err := ethadapter.Open(cfg)
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	callCtx, capture := ethguard.WithResult(ctx)
	balance, err := client.BalanceAt(callCtx, common.Address{}, nil)
	if err != nil {
		return err
	}
	result, published, err := capture.Result()
	if err != nil {
		return err
	}
	if published && result.Decision != nil {
		fmt.Printf("balance=%s status=%s support=%d/%d\n", balance, result.Decision.Status, len(result.Decision.Support), result.Decision.Adjudication.Basis)
	}
	fmt.Printf("status: %+v\n", client.Status())
	return nil
}
