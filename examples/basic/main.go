// Basic example: go run ./examples/basic -rpc-a https://rpc-a -rpc-b https://rpc-b
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/ethereum/go-ethereum/common"
)

func main() {
	a := flag.String("rpc-a", "", "first RPC endpoint")
	b := flag.String("rpc-b", "", "second independent RPC endpoint")
	flag.Parse()
	client, err := ethadapter.Dial(*a, *b)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	balance, err := client.BalanceAt(ctx, common.Address{}, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("balance:", balance)
}
