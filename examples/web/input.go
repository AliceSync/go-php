package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
)

const maxBody = 4096

func acceptsJSON(h http.Header) bool {
	if len(h.Values("Content-Type")) != 1 || len(h.Values("Content-Encoding")) != 0 {
		return false
	}
	typ, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	return err == nil && typ == "application/json" && (len(params) == 0 ||
		len(params) == 1 && strings.EqualFold(params["charset"], "utf-8"))
}

// Visit keys before decoding values so duplicate members cannot silently
// overwrite already validated fields. This schema contains only two objects.
func object(d *json.Decoder, field func(string) error) error {
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errOrder
	}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || field(key) != nil {
			return errOrder
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return errOrder
	}
	return nil
}

// Do not accept client-supplied prices, scripts, undeclared fields, partial
// orders, duplicate SKUs or trailing JSON. Only submitted lines need a qty.
func decodeOrder(data []byte) (order, error) {
	if len(data) > maxBody || !utf8.Valid(data) {
		return order{}, errOrder
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var o order
	lines := 0
	item := func(sku string) error {
		i := productIndex(sku)
		if i < 0 || o.qty[i] != 0 || d.Decode(&o.qty[i]) != nil || o.qty[i] < 1 || o.qty[i] > maxQuantity {
			return errOrder
		}
		lines++
		return nil
	}
	err := object(d, func(name string) error {
		switch name {
		case "tier":
			if o.tier != "" || d.Decode(&o.tier) != nil || o.tier == "" {
				return errOrder
			}
		case "delivery":
			if o.delivery != "" || d.Decode(&o.delivery) != nil || o.delivery == "" {
				return errOrder
			}
		case "items":
			if lines != 0 || object(d, item) != nil || lines == 0 {
				return errOrder
			}
		default:
			return errOrder
		}
		return nil
	})
	if err != nil || lines == 0 || o.tier == "" || o.delivery == "" {
		return order{}, errOrder
	}
	if _, err = d.Token(); err != io.EOF {
		return order{}, errOrder
	}
	return o, nil
}
