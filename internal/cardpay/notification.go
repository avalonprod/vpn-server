package cardpay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type Notification struct {
	TransactionID        int64
	PaymentTransactionID int64
	InvoiceID            string
	AccountID            string
	Status               Status
	Amount               string
	Currency             string
	OperationType        string
	ReasonCode           int
	Reason               string
	CardHolderMessage    string
	TestMode             bool
	Card                 Card
}

func (n *Notification) Subject() int64 {
	if n.PaymentTransactionID > 0 {
		return n.PaymentTransactionID
	}
	return n.TransactionID
}

func (r *Remote) ParseNotification(contentType string, body []byte) (*Notification, error) {
	return ParseNotification(contentType, body)
}

func ParseNotification(contentType string, body []byte) (*Notification, error) {
	fields, err := fieldsOf(contentType, body)
	if err != nil {
		return nil, err
	}

	transactionID := number(fields["transactionid"])
	if transactionID <= 0 {
		return nil, fmt.Errorf("cardpay: notification has no TransactionId")
	}

	month, year := expiry(fields["cardexpdate"])
	return &Notification{
		TransactionID:        transactionID,
		PaymentTransactionID: number(fields["paymenttransactionid"]),
		InvoiceID:            strings.TrimSpace(fields["invoiceid"]),
		AccountID:            strings.TrimSpace(fields["accountid"]),
		Status:               Status(strings.TrimSpace(fields["status"])),
		Amount:               strings.TrimSpace(fields["amount"]),
		Currency:             strings.ToUpper(strings.TrimSpace(fields["currency"])),
		OperationType:        strings.TrimSpace(fields["operationtype"]),
		ReasonCode:           int(number(fields["reasoncode"])),
		Reason:               strings.TrimSpace(fields["reason"]),
		CardHolderMessage:    strings.TrimSpace(fields["cardholdermessage"]),
		TestMode:             truthy(fields["testmode"]),
		Card: Card{
			Token:    strings.TrimSpace(fields["token"]),
			Mask:     mask(fields["cardfirstsix"], fields["cardlastfour"]),
			Type:     strings.TrimSpace(fields["cardtype"]),
			ExpMonth: month,
			ExpYear:  year,
		},
	}, nil
}

func fieldsOf(contentType string, body []byte) (map[string]string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("cardpay: notification body is empty")
	}

	if trimmed[0] == '{' || strings.Contains(strings.ToLower(contentType), "json") {
		return jsonFields(trimmed)
	}
	return formFields(trimmed)
}

func jsonFields(body []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("cardpay: notification is not json: %w", err)
	}

	fields := make(map[string]string, len(raw))
	for key, value := range raw {
		if text, ok := scalar(value); ok {
			fields[strings.ToLower(strings.TrimSpace(key))] = text
		}
	}
	return fields, nil
}

func formFields(body []byte) (map[string]string, error) {
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, fmt.Errorf("cardpay: notification is neither json nor a form: %w", err)
	}

	fields := make(map[string]string, len(values))
	for key, list := range values {
		if len(list) > 0 {
			fields[strings.ToLower(strings.TrimSpace(key))] = list[0]
		}
	}
	return fields, nil
}

func scalar(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case json.Number:
		return typed.String(), true
	case bool:
		return strconv.FormatBool(typed), true
	case nil:
		return "", true
	default:
		return "", false
	}
}

func number(value string) int64 {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}
