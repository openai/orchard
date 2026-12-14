package tart

import (
	"context"
	"fmt"

	"github.com/cirruslabs/orchard/internal/worker/vmmanager/base"
)

func (vm *VM) transfer(ctx context.Context, phase string, args ...string) error {
	vm.SetStatusMessage(phase + "...")
	progress := &progressWriter{report: func(percent int) {
		vm.SetStatusMessage(fmt.Sprintf("%s... %d%%", phase, percent))
	}}
	_, _, err := base.CmdWithStdout(ctx, vm.logger, tartCommandName, progress, args...)
	return err
}

// Tart emits line-buffered, standalone percentages on non-terminal stdout.
// Only accept those lines: registry messages and image names are not status
// updates. Keep at most the digits of one percentage across writes.
type progressWriter struct {
	report func(int)
	digits int
	value  int
	suffix bool
}

func (w *progressWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		switch {
		case b == '\n':
			if w.suffix && w.digits <= 3 && w.value <= 100 {
				w.report(w.value)
			}
			w.digits, w.value, w.suffix = 0, 0, false
		case w.digits > 3 || w.suffix:
			w.digits = 4
		case b >= '0' && b <= '9':
			w.digits++
			w.value = w.value*10 + int(b-'0')
		case b == '%' && w.digits > 0:
			w.suffix = true
		default:
			w.digits = 4
		}
	}
	return len(p), nil
}
