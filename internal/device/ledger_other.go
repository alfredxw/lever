//go:build !darwin && !linux

package device

import "context"

func registerLedgerProcess(int, string) func() { return nil }

func reapOrphanProcesses(context.Context, string) int { return 0 }
