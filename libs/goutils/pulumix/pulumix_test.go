package pulumix_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

func TestPulumix(t *testing.T) {
	t.Run("given typed Pulumi Output helpers", func(t *testing.T) {
		t.Run("when evaluating IsSet, Secret, Unsecret, OptionalString, OrDefaultString, and BoolFromString", func(t *testing.T) {
			// Arrange
			var (
				zeroIsSet  bool
				valIsSet   bool
				optEmpty   string
				optVal     string
				secretVal  string
				unsecVal   string
				defZero    string
				defBlank   string
				defNonZero string
				boolTrue   bool
				boolFall   bool
			)

			// Act
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				var zero pulumi.StringOutput
				zeroIsSet = pulumix.IsSet(zero)
				setOut := pulumi.String("hello").ToStringOutput()
				valIsSet = pulumix.IsSet(setOut)

				pulumix.OptionalString(nil).ApplyT(func(v string) error { optEmpty = v; return nil })
				pulumix.OptionalString(pulumi.String("ok")).ApplyT(func(v string) error { optVal = v; return nil })
				pulumix.OptionalSecretString(pulumi.String("tok")).ApplyT(func(v string) error { secretVal = v; return nil })
				pulumix.Unsecret(pulumix.Secret(setOut)).ApplyT(func(v string) error { unsecVal = v; return nil })
				pulumix.OrDefaultString(zero, "fallback").ApplyT(func(v string) error { defZero = v; return nil })
				pulumix.OrDefaultString(pulumi.String("  ").ToStringOutput(), "fallback").ApplyT(func(v string) error { defBlank = v; return nil })
				pulumix.OrDefaultString(pulumi.String(" custom ").ToStringOutput(), "fallback").ApplyT(func(v string) error { defNonZero = v; return nil })
				pulumix.BoolFromString(pulumi.String("true").ToStringOutput(), false).ApplyT(func(v bool) error { boolTrue = v; return nil })
				pulumix.BoolFromString(pulumi.String("nope").ToStringOutput(), true).ApplyT(func(v bool) error { boolFall = v; return nil })
				return nil
			}, pulumi.WithMocks("proj", "dev", testutils.NewPulumiMocks()))

			// Assert
			require.NoError(t, err)

			t.Run("then IsSet distinguishes zero and non-zero outputs", func(t *testing.T) {
				assert.False(t, zeroIsSet)
				assert.True(t, valIsSet)
			})

			t.Run("then OptionalString, Secret, and Unsecret resolve expected string values", func(t *testing.T) {
				assert.Equal(t, "", optEmpty)
				assert.Equal(t, "ok", optVal)
				assert.Equal(t, "tok", secretVal)
				assert.Equal(t, "hello", unsecVal)
			})

			t.Run("then OrDefaultString and BoolFromString apply fallbacks accurately", func(t *testing.T) {
				assert.Equal(t, "fallback", defZero)
				assert.Equal(t, "fallback", defBlank)
				assert.Equal(t, "custom", defNonZero)
				assert.True(t, boolTrue)
				assert.True(t, boolFall)
			})
		})
	})
}
