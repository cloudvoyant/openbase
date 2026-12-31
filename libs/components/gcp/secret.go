package gcp

import (
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/secretmanager"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// Secret reads the latest version of a Google Cloud Secret Manager secret in acc's GCP project
// (or DefaultPlatform's gcp.Account when acc is nil) and returns it as a Pulumi secret output.
func Secret(ctx *pulumi.Context, acc AccountInput, secretName string) pulumi.StringOutput {
	if ctx == nil || strings.TrimSpace(secretName) == "" {
		return pulumix.Secret(pulumi.String("").ToStringOutput())
	}
	resolvedAcc := acc
	if resolvedAcc == nil {
		if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
			resolvedAcc = LookupAccount(plat, "")
		}
	}
	var projectPtr pulumi.StringPtrInput
	if resolvedAcc != nil {
		projOut := resolvedAcc.gcpAccountValues().gcpProject
		if pulumix.IsSet(projOut) {
			projectPtr = nonEmptyStrPtrOutput(projOut)
		}
	}
	val := secretmanager.LookupSecretVersionOutput(ctx, secretmanager.LookupSecretVersionOutputArgs{
		Project: projectPtr,
		Secret:  pulumi.String(strings.TrimSpace(secretName)),
	}).SecretData()
	return pulumix.Secret(val)
}
