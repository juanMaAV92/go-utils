package sqs

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// open returns the body and the attributes of a message, taking off the envelope that
// SNS adds.
func open(msg types.Message) ([]byte, map[string]string) {
	body := aws.ToString(msg.Body)
	attrs := make(map[string]string, len(msg.MessageAttributes))
	for key, value := range msg.MessageAttributes {
		if value.StringValue != nil {
			attrs[key] = *value.StringValue
		} else {
			attrs[key] = string(value.BinaryValue)
		}
	}
	if !strings.Contains(body, `"Notification"`) || !strings.Contains(body, `"TopicArn"`) {
		return []byte(body), attrs
	}
	var envelope struct {
		Type, TopicArn    string
		Message           *string
		MessageAttributes map[string]struct{ Type, Value string }
	}
	if json.Unmarshal([]byte(body), &envelope) != nil ||
		envelope.Type != "Notification" || envelope.TopicArn == "" || envelope.Message == nil {
		return []byte(body), attrs
	}
	for key, a := range envelope.MessageAttributes {
		attrs[key] = a.Value
		if a.Type == "Binary" {
			if raw, err := base64.StdEncoding.DecodeString(a.Value); err == nil {
				attrs[key] = string(raw)
			}
		}
	}
	return []byte(*envelope.Message), attrs
}
