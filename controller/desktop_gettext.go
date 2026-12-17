package controller

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-ini/ini"
)

const moMagicLittle = 0x950412de
const moMagicBig = 0xde120495

type messageCatalog map[string]string

var messageCatalogCache sync.Map

func gettextDomain(section *ini.Section) string {
	for _, key := range []string{"X-GNOME-Gettext-Domain", "X-Ubuntu-Gettext-Domain"} {
		if domain := strings.TrimSpace(section.Key(key).String()); domain != "" {
			return domain
		}
	}
	return ""
}

func localizedDesktopName(section *ini.Section, locales []string) string {
	for _, locale := range locales {
		keys := []string{
			"Name[" + locale + "]",
			"Name[" + strings.ReplaceAll(locale, "_", "-") + "]",
		}
		for _, key := range keys {
			if value := strings.TrimSpace(section.Key(key).String()); value != "" {
				return value
			}
		}
	}
	return ""
}

func translateDesktopName(name, domain string, locales []string) string {
	if name == "" || domain == "" {
		return ""
	}
	for _, locale := range locales {
		for _, root := range []string{"/usr/share/locale", "/usr/local/share/locale"} {
			path := filepath.Join(root, locale, "LC_MESSAGES", domain+".mo")
			catalog := loadCachedCatalog(path)
			if catalog == nil {
				continue
			}
			if translated := catalog[name]; translated != "" {
				return translated
			}
		}
	}
	return ""
}

func localeIsChinese(locales []string) bool {
	if len(locales) == 0 {
		return false
	}
	return strings.HasPrefix(strings.ToLower(locales[0]), "zh")
}

func desktopLocales() []string {
	locales := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" || value == "C" || value == "POSIX" {
			return
		}
		if index := strings.IndexByte(value, '.'); index >= 0 {
			value = value[:index]
		}
		if index := strings.IndexByte(value, '@'); index >= 0 {
			value = value[:index]
		}
		value = strings.ReplaceAll(value, "-", "_")
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		locales = append(locales, value)
		if index := strings.IndexByte(value, '_'); index > 0 {
			base := value[:index]
			if !seen[base] {
				seen[base] = true
				locales = append(locales, base)
			}
		}
	}
	add(os.Getenv("LC_ALL"))
	add(os.Getenv("LC_MESSAGES"))
	add(os.Getenv("LANG"))
	for _, value := range strings.Split(os.Getenv("LANGUAGE"), ":") {
		add(value)
	}
	return locales
}

func loadCachedCatalog(path string) messageCatalog {
	if cached, ok := messageCatalogCache.Load(path); ok {
		return cached.(messageCatalog)
	}
	catalog, err := loadMessageCatalog(path)
	if err != nil {
		messageCatalogCache.Store(path, messageCatalog(nil))
		return nil
	}
	messageCatalogCache.Store(path, catalog)
	return catalog
}

func loadMessageCatalog(path string) (messageCatalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 28 {
		return nil, errors.New("invalid mo file: too short")
	}

	var order binary.ByteOrder = binary.LittleEndian
	magic := binary.LittleEndian.Uint32(data[0:4])
	if magic == moMagicBig {
		order = binary.BigEndian
		magic = moMagicLittle
	}
	if magic != moMagicLittle {
		return nil, errors.New("invalid mo file: bad magic")
	}

	count := order.Uint32(data[8:12])
	originalTable := uint64(order.Uint32(data[12:16]))
	translationTable := uint64(order.Uint32(data[16:20]))
	tableSize := uint64(count) * 8
	if originalTable+tableSize > uint64(len(data)) || translationTable+tableSize > uint64(len(data)) {
		return nil, errors.New("invalid mo file: bad table offset")
	}

	catalog := make(messageCatalog, count)
	for i := uint32(0); i < count; i++ {
		originalOffset := originalTable + uint64(i)*8
		translationOffset := translationTable + uint64(i)*8
		originalLength := uint64(order.Uint32(data[originalOffset : originalOffset+4]))
		originalStart := uint64(order.Uint32(data[originalOffset+4 : originalOffset+8]))
		translationLength := uint64(order.Uint32(data[translationOffset : translationOffset+4]))
		translationStart := uint64(order.Uint32(data[translationOffset+4 : translationOffset+8]))
		if originalStart+originalLength > uint64(len(data)) || translationStart+translationLength > uint64(len(data)) {
			continue
		}
		original := string(data[originalStart : originalStart+originalLength])
		translation := string(data[translationStart : translationStart+translationLength])
		if original == "" || translation == "" {
			continue
		}
		if null := strings.IndexByte(original, 0); null >= 0 {
			original = original[:null]
		}
		if null := strings.IndexByte(translation, 0); null >= 0 {
			translation = translation[:null]
		}
		if original != "" && translation != "" {
			catalog[original] = translation
		}
	}
	return catalog, nil
}
