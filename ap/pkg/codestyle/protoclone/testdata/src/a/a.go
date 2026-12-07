// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package a

import (
	userproto "example.com/proto"
	oldproto "github.com/golang/protobuf/proto"
	"google.golang.org/protobuf/proto"
)

type myMessage struct{}

func (*myMessage) ProtoReflect() {}
func (*myMessage) Reset()        {}
func (m *myMessage) Clone() *myMessage {
	return m
}

func Clone(m *myMessage) *myMessage {
	return m
}

func directCall(msg *myMessage) proto.Message {
	return proto.Clone(msg) // want `use proto\.CloneOf instead of proto\.Clone$`
}

func typeAssertedCall(msg *myMessage) *myMessage {
	return proto.Clone(msg).(*myMessage) // want `use proto\.CloneOf instead of proto\.Clone; the wrapping type assertion is no longer needed`
}

func parenthesizedTypeAssertedCall(msg *myMessage) *myMessage {
	return (proto.Clone(msg)).(*myMessage) // want `use proto\.CloneOf instead of proto\.Clone; the wrapping type assertion is no longer needed`
}

func interfaceTypeAssertedCall(msg proto.Message) *myMessage {
	return proto.Clone(msg).(*myMessage) // want `use proto\.CloneOf instead of proto\.Clone$`
}

func cloneOfCalls(msg *myMessage) (*myMessage, *myMessage) {
	return proto.CloneOf(msg), proto.CloneOf[*myMessage](msg)
}

func unrelatedCloneCalls(msg *myMessage) {
	_ = oldproto.Clone(msg)
	_ = userproto.Clone(msg)
	_ = Clone(msg)
	_ = msg.Clone()
}
