package types

import (
	"encoding/json/jsontext"
	"fmt"
)

// ByteArray is a slice of bytes that marshals and unmarshals as a JSON array of
// unsigned 8-bit integers (for example, [72, 101, 108, 108, 111]) rather than a
// base64-encoded string, matching Rust Vec<u8> serialization in the Oxide API.
type ByteArray []uint8

// MarshalJSONTo encodes ByteArray as a JSON array of numbers.
func (b ByteArray) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for _, v := range b {
		if err := enc.WriteToken(jsontext.Uint(uint64(v))); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndArray)
}

// UnmarshalJSONFrom decodes a JSON array of unsigned 8-bit integers into ByteArray.
func (b *ByteArray) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() == 'n' {
		if _, err := dec.ReadToken(); err != nil {
			return err
		}
		*b = nil
		return nil
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '[' {
		return fmt.Errorf("oxide/types: expected JSON array for ByteArray, got %s", tok.Kind())
	}
	out := make(ByteArray, 0)
	for dec.PeekKind() != ']' {
		t, err := dec.ReadToken()
		if err != nil {
			return err
		}
		if t.Kind() != '0' {
			return fmt.Errorf("oxide/types: expected JSON number in ByteArray, got %s", t.Kind())
		}
		n, err := t.Uint()
		if err != nil {
			return fmt.Errorf("oxide/types: invalid ByteArray element: %w", err)
		}
		if n > 255 {
			return fmt.Errorf("oxide/types: ByteArray element %d out of uint8 range", n)
		}
		out = append(out, uint8(n))
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	*b = out
	return nil
}
