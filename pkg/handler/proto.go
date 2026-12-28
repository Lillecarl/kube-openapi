/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"

	openapi_v2 "github.com/google/gnostic-models/openapiv2"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"k8s.io/kube-openapi/pkg/compressed"
)

// maxBatch limits how much JSON is parsed at once, except for a single member
// that is larger. The parsed form takes many times the memory of the JSON.
const maxBatch = 1 << 20

// Field numbers in OpenAPIv2.proto.
const (
	documentPaths       protowire.Number = 8
	documentDefinitions protowire.Number = 9
	pathsPath           protowire.Number = 2
	definitionsSchema   protowire.Number = 1
)

// protoConverter converts versions of one document from JSON to protobuf. It
// takes the bytes of an unchanged path or definition from its last result: the
// conversion of a member takes far longer than a search for it.
type protoConverter struct {
	last compressed.Document
	// members says where the last result holds the member with that hash.
	members map[memberHash]span
	// failed is the last document that is not valid, and err its error. Each
	// request asks again after an error, and an attempt takes longest then.
	failed string
	err    error
}

type memberHash [sha256.Size]byte

type span struct{ start, end int }

// convert returns the same bytes as ToProtoBinary, for each document that this
// accepts.
func (c *protoConverter) convert(document compressed.Document) (compressed.Document, error) {
	if c.err != nil && c.failed == document.SHA512() {
		return compressed.Document{}, c.err
	}
	json, err := document.Bytes()
	if err != nil {
		return compressed.Document{}, err
	}
	result, members, err := c.assemble(json)
	if err != nil {
		// This also gives the complete error for a document that is not valid.
		if result, err = ToProtoBinary(json); err != nil {
			c.failed, c.err = document.SHA512(), err
			return compressed.Document{}, err
		}
		members = nil
	}
	c.last, c.members = compressed.New(result), members
	return c.last, nil
}

func (c *protoConverter) assemble(json []byte) ([]byte, map[memberHash]span, error) {
	parts, err := splitDocument(json)
	if err != nil {
		return nil, nil, err
	}
	envelope, err := openapi_v2.ParseDocument(parts.envelope)
	if err != nil {
		return nil, nil, err
	}
	last, err := c.last.Bytes()
	if err != nil {
		return nil, nil, err
	}
	paths, err := c.membersToProto(last, pathsPath, parts.paths)
	if err != nil {
		return nil, nil, err
	}
	definitions, err := c.membersToProto(last, definitionsSchema, parts.definitions)
	if err != nil {
		return nil, nil, err
	}

	// The fields of a message are in the order of their numbers.
	out, err := proto.Marshal(&openapi_v2.Document{
		Swagger:  envelope.Swagger,
		Info:     envelope.Info,
		Host:     envelope.Host,
		BasePath: envelope.BasePath,
		Schemes:  envelope.Schemes,
		Consumes: envelope.Consumes,
		Produces: envelope.Produces,
	})
	if err != nil {
		return nil, nil, err
	}
	members := make(map[memberHash]span, len(parts.paths)+len(parts.definitions))
	join := func(field protowire.Number, start []byte, converted []convertedMember) {
		size := len(start)
		for _, member := range converted {
			size += len(member.proto)
		}
		out = protowire.AppendTag(out, field, protowire.BytesType)
		out = protowire.AppendVarint(out, uint64(size))
		out = append(out, start...)
		for _, member := range converted {
			members[member.hash] = span{len(out), len(out) + len(member.proto)}
			out = append(out, member.proto...)
		}
	}
	if envelope.Paths != nil {
		extensions, err := proto.Marshal(envelope.Paths)
		if err != nil {
			return nil, nil, err
		}
		join(documentPaths, extensions, paths)
	}
	if envelope.Definitions != nil {
		join(documentDefinitions, nil, definitions)
	}
	envelope.Swagger, envelope.Info, envelope.Host, envelope.BasePath = "", nil, "", ""
	envelope.Schemes, envelope.Consumes, envelope.Produces = nil, nil, nil
	envelope.Paths, envelope.Definitions = nil, nil
	out, err = proto.MarshalOptions{}.MarshalAppend(out, envelope)
	return out, members, err
}

type convertedMember struct {
	hash  memberHash
	proto []byte
}

func (c *protoConverter) membersToProto(last []byte, field protowire.Number, members [][]byte) ([]convertedMember, error) {
	result := make([]convertedMember, len(members))
	var batch []int
	size := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		raw := make([][]byte, len(batch))
		for i, index := range batch {
			raw[i] = members[index]
		}
		converted, err := parseMembers(field, raw)
		if err != nil {
			return err
		}
		for i, index := range batch {
			result[index].proto = converted[i]
		}
		batch, size = batch[:0], 0
		return nil
	}
	for i, member := range members {
		hash := sha256.New()
		hash.Write([]byte{byte(field)})
		hash.Write(member)
		hash.Sum(result[i].hash[:0])
		if known, ok := c.members[result[i].hash]; ok {
			result[i].proto = last[known.start:known.end]
			continue
		}
		if size+len(member) > maxBatch {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		batch, size = append(batch, i), size+len(member)
	}
	return result, flush()
}

// parseMembers converts members of paths or definitions to fields of the
// message Paths or Definitions.
func parseMembers(field protowire.Number, members [][]byte) ([][]byte, error) {
	start := `{"swagger":"2.0","info":{"title":"","version":""},"paths":{`
	if field == definitionsSchema {
		start += `},"definitions":{`
	}
	json := append([]byte(start), bytes.Join(members, []byte{','})...)
	document, err := openapi_v2.ParseDocument(append(json, "}}"...))
	if err != nil {
		return nil, err
	}
	var messages []proto.Message
	for _, path := range document.GetPaths().GetPath() {
		messages = append(messages, path)
	}
	for _, definition := range document.GetDefinitions().GetAdditionalProperties() {
		messages = append(messages, definition)
	}
	if len(messages) != len(members) {
		return nil, fmt.Errorf("%d of %d members converted", len(messages), len(members))
	}
	result := make([][]byte, len(messages))
	for i, message := range messages {
		value, err := proto.Marshal(message)
		if err != nil {
			return nil, err
		}
		result[i] = protowire.AppendBytes(protowire.AppendTag(nil, field, protowire.BytesType), value)
	}
	return result, nil
}

// documentParts holds a document without its paths and definitions, and each of
// those as `"name":value`, in the memory of the document.
type documentParts struct {
	envelope           []byte
	paths, definitions [][]byte
}

func splitDocument(json []byte) (*documentParts, error) {
	parts := &documentParts{}
	var envelope [][]byte
	dec := jsontext.NewDecoder(bytes.NewBuffer(json))
	// The offset is behind the token or value that was read last.
	name := func() ([]byte, error) {
		value, err := dec.ReadValue()
		end := int(dec.InputOffset())
		return json[end-len(value) : end], err
	}
	// member returns the name that was read last, and its value.
	member := func(name []byte) ([]byte, error) {
		start := int(dec.InputOffset()) - len(name)
		err := dec.SkipValue()
		return json[start:dec.InputOffset()], err
	}
	object := func(read func(raw []byte, name string) error) error {
		if token, err := dec.ReadToken(); err != nil {
			return err
		} else if token.Kind() != '{' {
			return errors.New("not an object")
		}
		for dec.PeekKind() != '}' {
			raw, err := name()
			if err != nil {
				return err
			}
			// A name can be written with escapes.
			decoded, err := jsontext.AppendUnquote(nil, raw)
			if err != nil {
				return err
			}
			if err := read(raw, string(decoded)); err != nil {
				return err
			}
		}
		_, err := dec.ReadToken()
		return err
	}
	err := object(func(raw []byte, name string) error {
		switch name {
		case "paths":
			// Extensions stay in the envelope.
			var rest [][]byte
			if err := object(func(raw []byte, name string) error {
				path, err := member(raw)
				if strings.HasPrefix(name, "/") {
					parts.paths = append(parts.paths, path)
				} else {
					rest = append(rest, path)
				}
				return err
			}); err != nil {
				return err
			}
			envelope = append(envelope, fmt.Appendf(nil, `"paths":{%s}`, bytes.Join(rest, []byte{','})))
			return nil
		case "definitions":
			envelope = append(envelope, []byte(`"definitions":{}`))
			return object(func(raw []byte, _ string) error {
				definition, err := member(raw)
				parts.definitions = append(parts.definitions, definition)
				return err
			})
		default:
			value, err := member(raw)
			envelope = append(envelope, value)
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, errors.New("data after the document")
	}
	parts.envelope = fmt.Appendf(nil, "{%s}", bytes.Join(envelope, []byte{','}))
	return parts, nil
}
