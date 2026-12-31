package soap

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	envelopeStart = `<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body>`
	envelopeEnd   = `</soap:Body></soap:Envelope>`
)

func marshalEnvelope(body any) ([]byte, error) {
	inner, err := xml.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("soap: encode the body: %w", err)
	}
	out := make([]byte, 0, len(envelopeStart)+len(inner)+len(envelopeEnd))
	return append(append(append(out, envelopeStart...), inner...), envelopeEnd...), nil
}

// unmarshalEnvelope decodes the content of Body into respBody, if it is not nil, or
// returns a *Fault. One decoder reads it all, so the namespaces declared in Envelope
// are known inside Body.
func unmarshalEnvelope(data []byte, respBody any) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = charsetReader

	root, err := nextStart(d)
	if err != nil {
		return err
	}
	if root == nil || root.Name.Local != "Envelope" {
		return errors.New("the root is not Envelope")
	}
	for {
		el, err := nextStart(d)
		if err != nil {
			return err
		}
		if el == nil {
			return errors.New("there is no Body")
		}
		if el.Name.Local == "Body" {
			break
		}
		if err := d.Skip(); err != nil {
			return err
		}
	}

	content, err := nextStart(d)
	switch {
	case err != nil:
		return err
	case content == nil:
		if respBody != nil {
			return errors.New("the Body is empty")
		}
	case content.Name.Local == "Fault":
		var f struct {
			Code   string `xml:"faultcode"`
			String string `xml:"faultstring"`
			Detail struct {
				XML string `xml:",innerxml"`
			} `xml:"detail"`
		}
		if err := d.DecodeElement(&f, content); err != nil {
			return err
		}
		return &Fault{Code: strings.TrimSpace(f.Code), String: f.String, Detail: f.Detail.XML}
	case respBody == nil:
		err = d.Skip()
	default:
		err = d.DecodeElement(respBody, content)
	}
	for err == nil { // a response cut after the content is not complete
		_, err = d.Token()
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// nextStart returns the next child of the current element, or nil if it has ended.
func nextStart(d *xml.Decoder) (*xml.StartElement, error) {
	for {
		token, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch el := token.(type) {
		case xml.StartElement:
			return &el, nil
		case xml.EndElement:
			return nil, nil
		}
	}
}

func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "us-ascii", "ascii":
		return input, nil
	case "iso-8859-1", "latin1":
		b, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		runes := make([]rune, len(b)) // in Latin-1 each byte is its own code point
		for i, c := range b {
			runes[i] = rune(c)
		}
		return strings.NewReader(string(runes)), nil
	default:
		return nil, fmt.Errorf("unknown encoding %q", charset)
	}
}
