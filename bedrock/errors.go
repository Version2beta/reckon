package bedrock

import (
	"errors"
	"fmt"

	"github.com/Version2beta/reckon"
	"github.com/aws/smithy-go"
)

// ProviderError classifies an allowlisted Bedrock rejection without retaining
// the underlying SDK error or its message. Status is zero for an event-stream
// exception after HTTP acceptance. The request ID is recorded separately in
// Reckon's response and attempt evidence when a valid header was observed.
type ProviderError struct {
	Class  string
	Status int
}

func (e *ProviderError) Error() string {
	if e.Status == 0 {
		return "Bedrock stream exception: " + e.Class
	}
	return fmt.Sprintf("Bedrock HTTP status %d: %s", e.Status, e.Class)
}

// Unwrap preserves the HTTP status contract without exposing the SDK error.
func (e *ProviderError) Unwrap() error {
	if e.Status == 0 {
		return nil
	}
	return &reckon.HTTPError{Status: e.Status}
}

func (e *ProviderError) Is(target error) bool {
	return e.Status == 0 && e.Class == "ThrottlingException" && target == ErrStreamThrottled
}

func providerClass(err error) string {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return ""
	}
	code := api.ErrorCode()
	switch code {
	case "AccessDeniedException", "InternalServerException", "ModelErrorException", "ModelNotReadyException",
		"ModelStreamErrorException", "ModelTimeoutException", "ResourceNotFoundException", "ServiceQuotaExceededException",
		"ServiceUnavailableException", "ThrottlingException", "ValidationException":
		return code
	}
	return ""
}
