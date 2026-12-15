package conversion

import (
	"time"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
)

func terminationGracePeriod(value *types.Duration, name string) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	duration := time.Duration(*value)
	if duration < 0 || duration%time.Second != 0 {
		return nil, diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".stop_grace_period", Message: "stop_grace_period requires a nonnegative whole-second duration; fractional values are not rounded"}
	}
	seconds := int64(duration / time.Second)
	return &seconds, nil
}
