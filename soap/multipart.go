package soap

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"strings"
)

// splitMultipart separates the envelope from the MTOM attachments. A response that is
// not multipart is all envelope.
func splitMultipart(contentType string, body []byte) (envelope []byte, attachments map[string][]byte, err error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return body, nil, nil
	}
	root := trimContentID(params["start"])
	attachments = make(map[string][]byte)
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for i := 0; ; i++ {
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		content, err := io.ReadAll(decodeTransfer(part.Header.Get("Content-Transfer-Encoding"), part))
		if err != nil {
			return nil, nil, err
		}
		id := trimContentID(part.Header.Get("Content-ID"))
		if (root != "" && id == root) || (root == "" && i == 0) {
			envelope = content
			continue
		}
		attachments[id] = content
	}
	if envelope == nil {
		return nil, nil, errors.New("the root part is missing")
	}
	return envelope, attachments, nil
}

func decodeTransfer(encoding string, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default:
		return r
	}
}

func trimContentID(id string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(id), "<"), ">")
}
