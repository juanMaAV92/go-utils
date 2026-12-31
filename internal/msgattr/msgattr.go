// Package msgattr puts the trace in the attributes of a message of SQS or SNS, and takes
// it out.
package msgattr

import (
	"context"
	"fmt"
	"maps"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Max is how many attributes a message may have.
const Max = 10

// WithTrace returns a copy of attrs with the trace of ctx. If it does not fit it is left
// out, and traced is false: a message matters more than its trace.
func WithTrace(ctx context.Context, attrs map[string]string) (all map[string]string, traced bool, err error) {
	if len(attrs) > Max {
		return nil, false, fmt.Errorf("%d attributes are more than %d", len(attrs), Max)
	}
	for key, value := range attrs {
		if key == "" || value == "" {
			return nil, false, fmt.Errorf("the attribute %q needs a name and a value", key)
		}
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	all = make(map[string]string, len(attrs)+len(carrier))
	maps.Copy(all, attrs)
	maps.Copy(all, carrier)
	if len(all) > Max {
		return maps.Clone(attrs), false, nil
	}
	return all, true, nil
}

// Extract returns ctx with the trace of the attributes, if they have one.
func Extract(ctx context.Context, attrs map[string]string) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier(attrs))
}

// Size is how much the attributes count in the size of a message.
func Size(attrs map[string]string) int {
	n := 0
	for key, value := range attrs {
		n += len(key) + len("String") + len(value)
	}
	return n
}
