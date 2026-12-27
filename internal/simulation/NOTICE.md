This package is a copy of go-algorand's `ledger/simulation` package
(github.com/algorand/go-algorand, release v5.1.2-stable, commit
395260b9073211c64c0d45d33f4dc9e0c92c2a27, Copyright (C) 2019-2026 Algorand
Foundation Ltd., AGPL-3.0). `tools/sync-upstream.py` makes the copy.

avmfork's only change: `simulator.go` takes any ledger that the block evaluator
accepts (`Ledger` interface) instead of `*data.Ledger`, so the simulate endpoint
runs against the fork. Everything else is unchanged so results match algod.
