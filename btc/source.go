package btc

import "context"

// Source supplies Bitcoin blocks with the value of every input they spend.
// Validators back it with their own pruned bitcoind (see RPCSource); tests
// and devnets use a Mock.
type Source interface {
	TipHeight(ctx context.Context) (int64, error)
	Block(ctx context.Context, height int64) (*Block, error)
}
