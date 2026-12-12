package bedrock

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/smithy-go"
)

// FailureKind is a machine-readable classification, not a retry decision.
type FailureKind string

const (
	InvalidRequest       FailureKind = "invalid_request"
	UnsupportedParameter FailureKind = "unsupported_parameter"
	IncompatibleModel    FailureKind = "incompatible_model"
	ValidationRejected   FailureKind = "validation_rejected"
	AuthorizationFailed  FailureKind = "authorization_failed"
	Throttled            FailureKind = "throttled"
	ModelUnavailable     FailureKind = "model_unavailable"
	ProviderFailure      FailureKind = "provider_failure"
	HTTPRejected         FailureKind = "http_rejected"
	InvalidResponse      FailureKind = "invalid_response"
	Truncated            FailureKind = "truncated"
	ExecutionUncertain   FailureKind = "execution_uncertain"
)

// Diagnostic contains only fixed classifications and recognized provider
// codes or stop reasons. Code is empty when an exact code is unavailable.
// Inspect the attempt separately for its request ID, delivery and usage.
type Diagnostic struct {
	Kind  FailureKind
	Code  string
	cause error
}

func (d *Diagnostic) Error() string {
	s := "Bedrock: " + string(d.Kind)
	if d.Code != "" {
		s += " (" + d.Code + ")"
	}
	var status *reckon.HTTPError
	if errors.As(d.cause, &status) {
		s += ": " + status.Error()
	}
	return s
}

func (d *Diagnostic) Unwrap() error { return d.cause }

func diagnostic(kind FailureKind, code string, cause error) *Diagnostic {
	return &Diagnostic{Kind: kind, Code: code, cause: cause}
}

// The SDK's decoded code may be arbitrary provider text, even on modeled
// errors. Only return canonical strings from this finite list, never an SDK
// error, provider message, body snippet, or nested diagnostic snapshot.
func serviceCode(err error) (FailureKind, string) {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return "", ""
	}
	switch strings.ToLower(api.ErrorCode()) {
	case "validationexception":
		return ValidationRejected, "ValidationException"
	case "serializationexception":
		return InvalidRequest, "SerializationException"
	case "accessdeniedexception":
		return AuthorizationFailed, "AccessDeniedException"
	case "unrecognizedclientexception":
		return AuthorizationFailed, "UnrecognizedClientException"
	case "expiredtokenexception":
		return AuthorizationFailed, "ExpiredTokenException"
	case "throttlingexception":
		return Throttled, "ThrottlingException"
	case "modelnotreadyexception":
		return ModelUnavailable, "ModelNotReadyException"
	case "resourcenotfoundexception":
		return ModelUnavailable, "ResourceNotFoundException"
	case "modeltimeoutexception":
		return ProviderFailure, "ModelTimeoutException"
	case "modelerrorexception":
		return ProviderFailure, "ModelErrorException"
	case "modelstreamerrorexception":
		return ProviderFailure, "ModelStreamErrorException"
	case "internalserverexception":
		return ProviderFailure, "InternalServerException"
	case "serviceunavailableexception":
		return ProviderFailure, "ServiceUnavailableException"
	case "servicequotaexceededexception":
		return ProviderFailure, "ServiceQuotaExceededException"
	default:
		return "", ""
	}
}

func attemptError(ctx context.Context, t *invocation, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		if t.sent && !t.delivery.Acknowledged {
			return diagnostic(ExecutionUncertain, "", canceled)
		}
		return canceled
	}
	if s := t.delivery.HTTPStatus; s != 0 && s != http.StatusOK {
		kind, code := serviceCode(err)
		if kind == "" {
			switch s {
			case http.StatusBadRequest:
				kind = ValidationRejected
			case http.StatusUnauthorized, http.StatusForbidden:
				kind = AuthorizationFailed
			case http.StatusNotFound:
				kind = ModelUnavailable
			default:
				kind = HTTPRejected
			}
		}
		var cause error = &reckon.HTTPError{Status: s}
		if errors.Is(err, reckon.ErrWireLimit) {
			cause = errors.Join(cause, reckon.ErrWireLimit)
		}
		return diagnostic(kind, code, cause)
	}
	for _, safe := range []error{ErrCredentialsExpired, reckon.ErrProtection, reckon.ErrWireLimit, reckon.ErrDisclosure, reckon.ErrBudget} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	if t.sent && !t.delivery.Acknowledged {
		return diagnostic(ExecutionUncertain, "", wire.ErrProtocol)
	}
	return streamError(err)
}

func streamError(err error) error {
	if errors.Is(err, reckon.ErrWireLimit) {
		return reckon.ErrWireLimit
	}
	var detail *Diagnostic
	if errors.As(err, &detail) {
		return detail
	}
	if kind, code := serviceCode(err); kind != "" {
		cause := wire.ErrProtocol
		if kind == Throttled {
			cause = ErrStreamThrottled
		}
		return diagnostic(kind, code, cause)
	}
	return diagnostic(InvalidResponse, "", wire.ErrProtocol)
}

// Preserve the UUID form observed from Bedrock. Ignore repeated, free-form,
// or reflected identifiers; none is needed for request admission or usage.
func requestID(header http.Header, sentBody []byte) string {
	ids := header.Values("X-Amzn-Requestid")
	if len(ids) != 1 || len(ids[0]) != 36 {
		return ""
	}
	id := ids[0]
	for i, c := range id {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return ""
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return ""
			}
		}
	}
	// UUID hex digits are case-insensitive, even in an opaque request ID.
	if bytes.Contains(bytes.ToLower(sentBody), bytes.ToLower([]byte(id))) {
		return ""
	}
	return id
}
