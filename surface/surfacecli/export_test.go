package surfacecli

import "os"

// SetInterrupts makes signals the ones that end a stream, until restore.
func SetInterrupts(signals ...os.Signal) (restore func()) {
	prev := interrupts
	interrupts = signals
	return func() { interrupts = prev }
}
