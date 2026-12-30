package testutils

import (
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

// MockRecord captures a single Pulumi resource registration observed by PulumiMocks.
type MockRecord struct {
	// Type is the Pulumi resource type token (for example "kubernetes:core/v1:ServiceAccount").
	Type string
	// Name is the logical Pulumi resource name.
	Name string
	// Inputs is a copy of the resource's registered input property map.
	Inputs resource.PropertyMap
}

// PulumiMocks implements pulumi.MockResourceMonitor for fast offline unit tests.
type PulumiMocks struct {
	mu      sync.Mutex
	records []MockRecord
}

// NewPulumiMocks returns a fresh PulumiMocks instance recording every created resource.
func NewPulumiMocks() *PulumiMocks {
	return &PulumiMocks{}
}

// NewResource records the resource registration and synthesizes standard mock outputs for RandomPassword and GCP Buckets/SAs.
func (m *PulumiMocks) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	m.records = append(m.records, MockRecord{
		Type:   args.TypeToken,
		Name:   args.Name,
		Inputs: args.Inputs.Copy(),
	})
	m.mu.Unlock()

	outs := args.Inputs.Copy()
	switch {
	case args.TypeToken == "random:index/randomPassword:RandomPassword":
		outs["result"] = resource.NewStringProperty("generated-random-password")
	case strings.HasPrefix(args.TypeToken, "gcp:storage/bucket:Bucket"):
		name := args.Inputs["name"].StringValue()
		outs["name"] = resource.NewStringProperty(name)
		outs["url"] = resource.NewStringProperty("gs://" + name)
	case args.TypeToken == "gcp:serviceaccount/account:Account":
		accountID := args.Inputs["accountId"].StringValue()
		project := args.Inputs["project"].StringValue()
		email := accountID + "@" + project + ".iam.gserviceaccount.com"
		outs["email"] = resource.NewStringProperty(email)
		outs["member"] = resource.NewStringProperty("serviceAccount:" + email)
	}
	return args.Name + "-id", outs, nil
}

// Call returns an empty property map for Pulumi provider invoke calls.
func (m *PulumiMocks) Call(pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return resource.PropertyMap{}, nil
}

// Count returns the number of recorded resources matching typeToken.
func (m *PulumiMocks) Count(typeToken string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.Type == typeToken {
			n++
		}
	}
	return n
}

// AssertCount asserts that exactly want resources matching typeToken were registered.
func (m *PulumiMocks) AssertCount(t *testing.T, typeToken string, want int) {
	t.Helper()
	require.Equal(t, want, m.Count(typeToken), "unexpected count for %s", typeToken)
}

// Find returns all recorded resources matching typeToken.
func (m *PulumiMocks) Find(typeToken string) []MockRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MockRecord
	for _, r := range m.records {
		if r.Type == typeToken {
			out = append(out, r)
		}
	}
	return out
}
