// Package diagnostic defines conversion diagnostics without depending on a CLI.
package diagnostic

import "fmt"

// Diagnostic identifies a conversion warning or error without CLI formatting.
type Diagnostic struct {
	Code    string
	Path    string
	Message string
}

// Error formats the stable code, input path and explanatory message.
func (d Diagnostic) Error() string {
	return fmt.Sprintf("%s: %s: %s", d.Code, d.Path, d.Message)
}
