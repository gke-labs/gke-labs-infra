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

package aliased

import pbproto "google.golang.org/protobuf/proto"

type myMessage struct{}

func (*myMessage) ProtoReflect() {}

func aliasedDirectCall(msg *myMessage) pbproto.Message {
	return pbproto.Clone(msg) // want `use proto\.CloneOf instead of proto\.Clone$`
}

func aliasedTypeAssertedCall(msg *myMessage) *myMessage {
	return pbproto.Clone(msg).(*myMessage) // want `use proto\.CloneOf instead of proto\.Clone; the wrapping type assertion is no longer needed`
}

func aliasedCloneOf(msg *myMessage) *myMessage {
	return pbproto.CloneOf(msg)
}
