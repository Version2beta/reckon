package bedrock

import (
	"bytes"
	"io"
	"mime"

	"github.com/Version2beta/reckon/internal/jsonvalue"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/eventstream"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Smithy's shape decoder may stop after the first JSON value. Validate the
// complete payload of each frame before handing it to the SDK. The stream's
// capped HTTP reader still owns wire limits and EOF evidence; replay only this
// one frame to the SDK for typed event and exception decoding.
type eventJSONProtocol struct{ smithyhttp.ClientProtocol }

func (p eventJSONProtocol) DeserializeEventMessage(schema *smithy.Schema, types *smithy.TypeRegistry, body io.Reader) (smithy.Deserializable, error) {
	var raw bytes.Buffer
	frame, err := eventstream.NewDecoder().Decode(io.TeeReader(body, &raw), nil)
	if err != nil {
		return nil, err
	}
	if jsonEventPayload(frame) {
		if _, err := jsonvalue.Parse(frame.Payload); err != nil {
			return nil, wire.ErrProtocol
		}
	}
	return p.ClientProtocol.DeserializeEventMessage(schema, types, &raw)
}

func jsonEventPayload(frame eventstream.Message) bool {
	if kind := frame.Headers.Get(eventstream.MessageTypeHeader); kind != nil {
		// ConverseStream's modeled events and exceptions carry JSON. Validate
		// it even if the sender did not label the content type.
		switch kind.String() {
		case eventstream.EventMessageType, eventstream.ExceptionMessageType:
			return true
		}
	}
	// Header-only event-stream errors have no JSON document to validate.
	if ct := frame.Headers.Get(eventstream.ContentTypeHeader); ct != nil && len(frame.Payload) != 0 {
		media, _, _ := mime.ParseMediaType(ct.String())
		return media == "application/json"
	}
	return false
}
