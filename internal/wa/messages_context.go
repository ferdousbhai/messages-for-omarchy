package wa

import (
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func contextInfoForMessage(m *waProto.Message) *waProto.ContextInfo {
	if m == nil {
		return nil
	}
	if creation := pickPollCreation(m); creation != nil {
		if ci := creation.GetContextInfo(); ci != nil {
			return ci
		}
	}
	var found *waProto.ContextInfo
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Message() == nil || fd.IsList() || fd.IsMap() {
			return true
		}
		content := v.Message()
		field := content.Descriptor().Fields().ByName("contextInfo")
		if field == nil || field.Message() == nil || field.IsList() || !content.Has(field) {
			return true
		}
		if ci, ok := content.Get(field).Message().Interface().(*waProto.ContextInfo); ok && ci != nil {
			found = ci
			return false
		}
		return true
	})
	return found
}
