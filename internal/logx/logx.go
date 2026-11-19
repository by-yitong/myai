package logx

import (
	"fmt"
	"os"
)

func PrintToStderr(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}
