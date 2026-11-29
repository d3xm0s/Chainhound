package chains

import "context"

// ReadFinished runs serially after each independent read settles.
type ReadFinished func(stage, network string) error

type finishedRead struct{ stage, network string }

func collectReads(ctx context.Context, cancel context.CancelFunc, done <-chan finishedRead, count int, finish ReadFinished) error {
	var firstErr error
	for i := 0; i < count; i++ {
		result := <-done
		if firstErr != nil {
			continue
		}
		if err := notifyRead(ctx, finish, result.stage, result.network); err != nil {
			firstErr = err
			cancel()
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func notifyRead(ctx context.Context, finish ReadFinished, stage, network string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if finish != nil {
		return finish(stage, network)
	}
	return nil
}

func BalanceReadCount(adapter Adapter) int {
	if evm, ok := adapter.(*EVM); ok {
		return len(evm.Networks)
	}
	return 1
}

func TransferReadCount(adapter Adapter) int {
	if evm, ok := adapter.(*EVM); ok {
		count := len(evm.Networks)
		for _, n := range evm.Networks {
			if n.Name == "ethereum" {
				count++
			}
		}
		return count
	}
	return 1
}

func ReadInfoProgress(ctx context.Context, adapter Adapter, addr string, finish ReadFinished) (*AddressInfo, Coverage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Coverage{}, err
	}
	if evm, ok := adapter.(*EVM); ok {
		rows, coverage, err := evm.NetworkActivityProgress(ctx, addr, finish)
		if err != nil {
			return nil, coverage, err
		}
		info, err := evmAddressInfo(addr, rows, coverage)
		return info, coverage, err
	}
	info, err := adapter.Info(addr)
	var c Coverage
	c.record(addr, adapter.Chain(), "", "account", err)
	if observedErr := notifyRead(ctx, finish, "balance", adapter.Chain()); observedErr != nil {
		return nil, c, observedErr
	}
	return info, c, err
}

// Some non-EVM adapters only expose a synchronous call. Retain the slot until
// it returns, even if the request or the fanout worker has already timed out.
var legacyTransferSlots = make(chan struct{}, 24)

func ReadTransfersProgress(ctx context.Context, adapter Adapter, addr string, limit int, finish ReadFinished) ([]Transfer, Coverage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Coverage{}, err
	}
	if evm, ok := adapter.(*EVM); ok {
		return evm.transfersProgress(ctx, addr, limit, finish)
	}
	select {
	case legacyTransferSlots <- struct{}{}:
		defer func() { <-legacyTransferSlots }()
	case <-ctx.Done():
		return nil, Coverage{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, Coverage{}, err
	}
	rows, c := ReadTransfers(adapter, addr, limit)
	return rows, c, notifyRead(ctx, finish, "transfers", adapter.Chain())
}
