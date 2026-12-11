package ir

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

func (b *builder) buildResponse(op *openapi.Operation) (ResponseDef, error) {
	var result ResponseDef
	for _, key := range mapKeys(op.Responses) {
		if key == "default" || len(key) == 3 && (key[0] == '4' || key[0] == '5') {
			continue
		}
		code, err := strconv.Atoi(key)
		if err != nil || len(key) != 3 || (code < 200 || code >= 300) && code != 101 && code != 303 {
			return ResponseDef{}, fmt.Errorf("unsupported response status %q", key)
		}
		next, err := b.responseForStatus(code, op.Responses[key])
		if err != nil {
			return ResponseDef{}, fmt.Errorf("response %s: %w", key, err)
		}
		if result.Kind == "" {
			result = next
		} else if result.Kind != next.Kind || !reflect.DeepEqual(result.Type, next.Type) {
			return ResponseDef{}, fmt.Errorf("incompatible success responses %d and %d", result.StatusCodes[0], code)
		}
		result.StatusCodes = append(result.StatusCodes, code)
	}
	if result.Kind != "" {
		return result, nil
	}
	if op.IsWebSocket() {
		return ResponseDef{Kind: ResponseWebSocket, StatusCodes: []int{101}}, nil
	}
	if raw, ok := op.Responses["default"]; ok {
		resp, err := b.responseForStatus(0, raw)
		if err != nil {
			return ResponseDef{}, fmt.Errorf("response default: %w", err)
		}
		return resp, nil
	}
	return ResponseDef{}, fmt.Errorf("missing success response")
}

func (b *builder) responseForStatus(code int, raw *openapi.Response) (ResponseDef, error) {
	r, err := b.doc.ResolveResponse(raw)
	if err != nil {
		return ResponseDef{}, err
	}
	if len(r.Content) == 0 {
		switch code {
		case 101:
			return ResponseDef{Kind: ResponseWebSocket}, nil
		case 303:
			return ResponseDef{Kind: ResponseRedirect}, nil
		case 0: // Default-only endpoints may stream an unspecified body.
			return ResponseDef{Kind: ResponseRaw}, nil
		default:
			return ResponseDef{Kind: ResponseEmpty}, nil
		}
	}
	if code == 101 || code == 303 || code == 204 || len(r.Content) != 1 {
		return ResponseDef{}, fmt.Errorf("unsupported response content %v", mapKeys(r.Content))
	}
	media := mapKeys(r.Content)[0]
	mt := r.Content[media]
	if mt == nil {
		return ResponseDef{}, fmt.Errorf("missing media definition for %s", media)
	}
	switch media {
	case "application/octet-stream", "*/*":
		if err := checkBinary(mt.Schema); err != nil {
			return ResponseDef{}, fmt.Errorf("%s: %w", media, err)
		}
		return ResponseDef{Kind: ResponseRaw}, nil
	case "application/json":
		tr, err := b.buildTypeRef(mt.Schema)
		if err != nil {
			return ResponseDef{}, fmt.Errorf("%s: %w", media, err)
		}
		if td := b.types[tr.Named]; td != nil && td.Kind == TypeDefResultsPage {
			return ResponseDef{Kind: ResponsePage, Type: tr, PageItem: td.PageItem}, nil
		}
		return ResponseDef{Kind: ResponseJSON, Type: tr}, nil
	default:
		return ResponseDef{}, fmt.Errorf("unsupported content type %q", media)
	}
}

func checkBinary(s *openapi.Schema) error {
	if s == nil {
		return nil
	}
	if err := checkShape(s); err != nil {
		return err
	}
	if s.Ref != "" || s.OneOf != nil || s.AllOf != nil || s.Enum != nil || s.Type != "" && (s.Type != "string" || s.Format != "binary") {
		return fmt.Errorf("expected binary string or unspecified stream schema")
	}
	return nil
}
