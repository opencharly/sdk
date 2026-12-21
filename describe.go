package sdk

import (
	"context"
	"encoding/json"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Meta answers the `describe` row of a plugin's CharlyServer (D-PROTO-5): the plugin's module and
// the methods it serves per key, and nothing else. A plugin's server embeds it and implements the
// rows of the roles it provides; a row it does not implement answers Unimplemented.
type Meta struct {
	pb.UnimplementedCharlyServer
	describe spec.DescribeOutput
}

// NewMeta returns the describe half of a plugin's CharlyServer.
func NewMeta(describe spec.DescribeOutput) *Meta { return &Meta{describe: describe} }

// Describe refuses a reply that is not of #DescribeOutput, so a plugin that cannot say what it is
// fails its handshake naming the field instead of being admitted on a partial answer.
func (m *Meta) Describe(context.Context, *pb.Empty) (*pb.DescribeOutput, error) {
	if err := ValidateGenerated("#DescribeOutput", m.describe); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(m.describe)
	if err != nil {
		return nil, err
	}
	return &pb.DescribeOutput{Describe: raw}, nil
}
