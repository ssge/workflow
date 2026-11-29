package application

import "errors"

// Correlation is a validated Correlate payload.
type Correlation struct {
	MessageName, CorrelationKey string
	Variables                   map[string]any
}

// ParseCorrelation validates a Correlate payload already decoded by
// evaluator.ParseVariables, so that every transport and the engine admit the
// same commands. Variables are required; a message without writes sends {}.
func ParseCorrelation(payload map[string]any) (Correlation, error) {
	if len(payload) != 3 {
		return Correlation{}, errors.New("Correlate requires exactly messageName, correlationKey and variables")
	}
	name, _ := payload["messageName"].(string)
	key, _ := payload["correlationKey"].(string)
	variables, ok := payload["variables"].(map[string]any)
	if name == "" || key == "" {
		return Correlation{}, errors.New("messageName and correlationKey must be non-empty strings")
	}
	if !ok {
		return Correlation{}, errors.New("variables must be an object")
	}
	return Correlation{MessageName: name, CorrelationKey: key, Variables: variables}, nil
}
