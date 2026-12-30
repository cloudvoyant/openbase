package goutils_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/cloudvoyant/openbase/libs/goutils"
)

func TestValues(t *testing.T) {
	t.Run("given OrDefault", func(t *testing.T) {
		t.Run("when called with strings", func(t *testing.T) {
			// Act
			trimmed := goutils.OrDefault("  prod  ", "dev")
			blank := goutils.OrDefault("   ", "dev")
			empty := goutils.OrDefault("", "dev")

			t.Run("then returns trimmed non-blank value and falls back on blank or empty", func(t *testing.T) {
				// Assert
				assert.Equal(t, "prod", trimmed)
				assert.Equal(t, "dev", blank)
				assert.Equal(t, "dev", empty)
			})
		})

		t.Run("when called with non-string comparable types", func(t *testing.T) {
			// Act
			gotInt := goutils.OrDefault(0, 8080)
			keptInt := goutils.OrDefault(3000, 8080)
			gotBool := goutils.OrDefault(false, true)

			t.Run("then falls back on zero values and preserves non-zero values", func(t *testing.T) {
				// Assert
				assert.Equal(t, 8080, gotInt)
				assert.Equal(t, 3000, keptInt)
				assert.True(t, gotBool)
			})
		})
	})

	t.Run("given SplitCSV", func(t *testing.T) {
		t.Run("when splitting comma-separated values with blanks", func(t *testing.T) {
			// Act
			got := goutils.SplitCSV(" a , , b,c ")

			t.Run("then returns trimmed non-empty items", func(t *testing.T) {
				// Assert
				assert.Equal(t, []string{"a", "b", "c"}, got)
			})
		})
	})
}
