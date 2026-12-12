package btc

import (
	"context"

	"github.com/btcsuite/btcd/wire"
)

// Source supplies Bitcoin blocks with the value of every input they spend.
// Validators back it with their own pruned bitcoind (see RPCSource); tests
// and devnets use a Mock.
type Source interface {
	TipHeight(ctx context.Context) (int64, error)
	Block(ctx context.Context, height int64) (*Block, error)
	// Header returns a block header. Pruned nodes keep every header.
	Header(ctx context.Context, height int64) (wire.BlockHeader, error)
}
