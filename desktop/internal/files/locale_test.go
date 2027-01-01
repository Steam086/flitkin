package files

import (
	"os"
	"testing"

	"flitkin/internal/i18n"
)

func TestMain(m *testing.M) {
	i18n.SetLanguage(i18n.Chinese)
	os.Exit(m.Run())
}
