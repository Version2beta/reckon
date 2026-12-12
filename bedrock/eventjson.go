package bedrock

import (
	"bytes"
	"encoding/binary"
	"io"
	"mime"
	"unicode/utf8"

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
	// Smithy checked the prelude's lengths and both CRCs, but can interpret
	// EOF inside a header name as the end of the header section.
	const prelude, checksum = 12, 4
	data := raw.Bytes()
	if len(data) < prelude+checksum || uint64(binary.BigEndian.Uint32(data[:4])) != uint64(len(data)) {
		return nil, wire.ErrProtocol
	}
	headerLen := binary.BigEndian.Uint32(data[4:8])
	if uint64(headerLen) > uint64(len(data)-prelude-checksum) || !completeEventHeaders(data[prelude:prelude+int(headerLen)]) {
		return nil, wire.ErrProtocol
	}
	if jsonEventPayload(frame) {
		if _, err := jsonvalue.Parse(frame.Payload); err != nil {
			return nil, wire.ErrProtocol
		}
	}
	return p.ClientProtocol.DeserializeEventMessage(schema, types, &raw)
}

// Check the on-wire header boundaries without relying on the SDK to preserve
// undecoded bytes or repeated names. The SDK still decodes the header values.
func completeEventHeaders(headers []byte) bool {
	seen := make(map[string]struct{})
	for len(headers) != 0 {
		nameLen := int(headers[0])
		if nameLen == 0 || len(headers) < nameLen+2 || !utf8.Valid(headers[1:1+nameLen]) {
			return false
		}
		name := string(headers[1 : 1+nameLen])
		if _, exists := seen[name]; exists {
			return false
		}
		seen[name] = struct{}{}
		kind := headers[1+nameLen]
		headers = headers[nameLen+2:]
		var size int
		switch kind {
		case 0, 1: // booleans have no value bytes
		case 2: // byte
			size = 1
		case 3: // short
			size = 2
		case 4: // integer
			size = 4
		case 5, 8: // long, timestamp
			size = 8
		case 6, 7: // length-prefixed byte array, string
			if len(headers) < 2 {
				return false
			}
			size = int(binary.BigEndian.Uint16(headers[:2]))
			headers = headers[2:]
		case 9: // UUID
			size = 16
		default:
			return false
		}
		if len(headers) < size || kind == 7 && !utf8.Valid(headers[:size]) {
			return false
		}
		headers = headers[size:]
	}
	return true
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
