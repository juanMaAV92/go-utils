package soap_test

import (
	"context"
	"encoding/xml"
	"errors"
	"log"

	"github.com/juanMaAV92/go-utils/httpclient"
	"github.com/juanMaAV92/go-utils/soap"
)

type GetUser struct {
	XMLName xml.Name `xml:"urn:users GetUser"`
	ID      string   `xml:"id"`
}

type GetUserResponse struct {
	XMLName xml.Name `xml:"urn:users GetUserResponse"`
	Name    string   `xml:"name"`
}

func Example() {
	users := soap.NewClient(httpclient.New(nil, httpclient.WithServiceName("users")), nil, "https://example.com/users")
	var out GetUserResponse
	_, err := users.Call(context.Background(), "urn:users/GetUser", GetUser{ID: "1"}, &out)
	if e, ok := errors.AsType[*soap.TransportError](err); ok && !e.Sent {
		log.Print("it did not reach the service, so trying again is safe")
	}
}
