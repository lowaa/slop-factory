package api_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	adminv1 "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/admin/v1"
	slopvoicev1 "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
)

// carries is every text field that an administrator's client can receive, and
// what makes it safe to send. A new one fails the test until it is here:
// docs/administration.md has what may never be sent.
var carries = map[protoreflect.FullName]string{
	"slopvoice.v1.Component.kind":   "fixed set",
	"slopvoice.v1.Component.reason": "fixed set",

	"slopvoice.v1.SpokenDefaults.quiet_hours": "two times of day",
	"slopvoice.v1.SpeechOptions.names":        "never set: the configuration has no such default",

	"slopvoice.admin.v1.ProfileRef.kind":                          "fixed set",
	"slopvoice.admin.v1.ProfileRef.name":                          "checked name",
	"slopvoice.admin.v1.ProviderHealth.profile":                   "checked name",
	"slopvoice.admin.v1.CheckConfigurationResponse.needs_restart": "fixed set",
	"slopvoice.admin.v1.ConfigurationProblem.setting":             "setting's name, never its value",
	"slopvoice.admin.v1.KindSettings.kind":                        "fixed set",
	"slopvoice.admin.v1.KindSettings.selected":                    "checked name",
	"slopvoice.admin.v1.KindSettings.offered":                     "checked name",
	"slopvoice.admin.v1.Profile.name":                             "checked name",
	"slopvoice.admin.v1.Profile.adapter":                          "fixed set",
	"slopvoice.admin.v1.Profile.model":                            "model's name, as config check shows",
	"slopvoice.admin.v1.Profile.device":                           "fixed form",
	"slopvoice.admin.v1.Profile.voices":                           "voices' names, as pages are offered",
	"slopvoice.admin.v1.Destination.host":                         "host and port alone",
	"slopvoice.admin.v1.GraphicsCard.vendor":                      "fixed set",
	"slopvoice.admin.v1.GraphicsCard.pci_id":                      "from the hardware",
	"slopvoice.admin.v1.Model.name":                               "checked name",
	"slopvoice.admin.v1.Model.kind":                               "fixed set",
	"slopvoice.admin.v1.Model.adapter":                            "fixed set",
	"slopvoice.admin.v1.Model.licence":                            "catalogue's words, written to be shown",
	"slopvoice.admin.v1.Model.description":                        "catalogue's words, written to be shown",
	"slopvoice.admin.v1.Model.devices":                            "fixed set",
	"slopvoice.admin.v1.Model.voices":                             "catalogue's names",
	"slopvoice.admin.v1.Preset.name":                              "checked name",
	"slopvoice.admin.v1.Preset.description":                       "catalogue's words, written to be shown",
	"slopvoice.admin.v1.Preset.models":                            "checked name",
	"slopvoice.admin.v1.Job.id":                                   "made by the server",
	"slopvoice.admin.v1.Job.names":                                "checked name, from the request",
	"slopvoice.admin.v1.Download.model":                           "checked name",
	"slopvoice.admin.v1.ModelOutcome.model":                       "checked name",
	"slopvoice.admin.v1.ModelOutcome.failure":                     "fixed set",
	"slopvoice.admin.v1.ReloadResult.needs_restart":               "fixed set",
	"slopvoice.admin.v1.AppliedProfile.kind":                      "fixed set",
	"slopvoice.admin.v1.AppliedProfile.profile":                   "checked name",
	"slopvoice.admin.v1.AppliedProfile.reason":                    "fixed set",
	"slopvoice.admin.v1.JobFailure.code":                          "fixed set",
	"slopvoice.admin.v1.ProviderProblem.model":                    "model's name, as config check shows",
	"slopvoice.admin.v1.ProviderProblem.reason":                   "fixed set",
}

func service(t *testing.T, file protoreflect.FileDescriptor) protoreflect.ServiceDescriptor {
	t.Helper()
	require.Equal(t, 1, file.Services().Len())
	return file.Services().Get(0)
}

// received is every text field that s can answer with, however deep.
func received(s protoreflect.ServiceDescriptor) []protoreflect.FullName {
	found := map[protoreflect.FullName]bool{}
	seen := map[protoreflect.FullName]bool{}
	var walk func(protoreflect.MessageDescriptor)
	walk = func(m protoreflect.MessageDescriptor) {
		if seen[m.FullName()] {
			return
		}
		seen[m.FullName()] = true
		for i := range m.Fields().Len() {
			f := m.Fields().Get(i)
			switch f.Kind() {
			case protoreflect.StringKind, protoreflect.BytesKind:
				found[f.FullName()] = true
			case protoreflect.MessageKind, protoreflect.GroupKind:
				walk(f.Message())
			}
		}
	}
	for i := range s.Methods().Len() {
		walk(s.Methods().Get(i).Output())
	}
	return slices.Sorted(maps.Keys(found))
}

// unlisted is the text fields of s that nobody has accounted for.
func unlisted(s protoreflect.ServiceDescriptor) []protoreflect.FullName {
	return slices.DeleteFunc(received(s), func(f protoreflect.FullName) bool { return carries[f] != "" })
}

// unsafe is the methods of s that a browser could be made to call without a
// preflight, or that wouldn't be checked again while they last.
func unsafe(s protoreflect.ServiceDescriptor) []protoreflect.Name {
	var found []protoreflect.Name
	for i := range s.Methods().Len() {
		m := s.Methods().Get(i)
		options, _ := m.Options().(*descriptorpb.MethodOptions)
		// Connect serves a method without side effects to a plain GET.
		if m.IsStreamingClient() || m.IsStreamingServer() ||
			options.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			found = append(found, m.Name())
		}
	}
	return found
}

func TestEveryTextFieldIsAccountedFor(t *testing.T) {
	t.Parallel()
	admin := service(t, adminv1.File_slopvoice_admin_v1_admin_proto)
	assert.Empty(t, unlisted(admin), "say in carries what makes it safe to send, or don't send it")
	assert.Equal(t, slices.Sorted(maps.Keys(carries)), received(admin), "carries has a field that is gone")
}

func TestMethodsAreCheckedOnEachCall(t *testing.T) {
	t.Parallel()
	assert.Empty(t, unsafe(service(t, adminv1.File_slopvoice_admin_v1_admin_proto)))
}

// The tests above find what they are for: a schema with a leak and with
// methods that skip a preflight.
func TestFindsWhatIsWrong(t *testing.T) {
	t.Parallel()
	raw := protodesc.ToFileDescriptorProto(adminv1.File_slopvoice_admin_v1_admin_proto)
	for _, m := range raw.GetMessageType() {
		if m.GetName() == "Profile" {
			for _, name := range []string{"credential_file", "endpoint"} {
				m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
					Name: proto.String(name), Number: proto.Int32(int32(100 + len(m.GetField()))),
					Type:  descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				})
			}
		}
	}
	for _, m := range raw.GetService()[0].GetMethod() {
		switch m.GetName() {
		case "ListModels":
			m.Options = &descriptorpb.MethodOptions{IdempotencyLevel: descriptorpb.MethodOptions_NO_SIDE_EFFECTS.Enum()}
		case "GetJob":
			m.ServerStreaming = proto.Bool(true)
		}
	}
	file, err := protodesc.NewFile(raw, protoregistry.GlobalFiles)
	require.NoError(t, err)
	bad := service(t, file)
	assert.Equal(t, []protoreflect.FullName{
		"slopvoice.admin.v1.Profile.credential_file", "slopvoice.admin.v1.Profile.endpoint",
	}, unlisted(bad))
	assert.Equal(t, []protoreflect.Name{"ListModels", "GetJob"}, unsafe(bad))
}

// Whoever may talk isn't by that an administrator, at a gateway either, whose
// rules go by path.
func TestAdministrationIsApartFromVoice(t *testing.T) {
	t.Parallel()
	voice := service(t, slopvoicev1.File_slopvoice_v1_voice_proto)
	assert.False(t, strings.HasPrefix("/"+adminv1.AdminServiceName+"/", "/"+string(voice.ParentFile().Package())+"."))
}

// An older client keeps working when a newer server says more.
func TestAnOlderClientReadsANewerAnswer(t *testing.T) {
	t.Parallel()
	raw, err := proto.Marshal(&adminv1.GetJobResponse{Job: &adminv1.Job{Id: "one", State: adminv1.JobState(99)}})
	require.NoError(t, err)
	raw = protowire.AppendTag(raw, 1000, protowire.BytesType)
	raw = protowire.AppendString(raw, "new")
	got := &adminv1.GetJobResponse{}
	require.NoError(t, proto.Unmarshal(raw, got))
	assert.Equal(t, "one", got.GetJob().GetId())
	assert.Equal(t, adminv1.JobState(99), got.GetJob().GetState())
}
