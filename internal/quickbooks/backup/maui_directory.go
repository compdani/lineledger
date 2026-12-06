package backup

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"slices"
	"strings"
)

// Duplicate-name checks need the whole list, so keep every name a normal
// company file has. The byte cap still bounds the staged report.
const (
	mauiDirectoryPreviewLimit = 2000
	mauiDirectoryPreviewBytes = 256 << 10
)

// MAUIDirectoryPreview contains source display names and relationships verified
// against the native lists. It omits employee records and contact detail fields.
type MAUIDirectoryPreview struct {
	Contacts []MAUIContactPreview `json:"contacts,omitempty"`
	Classes  []MAUIClassPreview   `json:"classes,omitempty"`
	Totals   map[string]int       `json:"totals"`
}

type MAUIContactPreview struct {
	ID       uint32 `json:"id"`
	ParentID uint16 `json:"-"`
	Role     string `json:"role"`
	Name     string `json:"name"`
}

type MAUIClassPreview struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
}

type mauiContactFragments struct {
	first    []byte
	final    bool
	tails    [][]byte
	conflict bool
}

type mauiDirectoryProbe struct {
	contacts map[uint32]*mauiContactFragments
	classes  map[uint32]string
	used     int
	limited  bool
}

func (p *mauiDirectoryProbe) observe(group uint16, id uint32, flag byte, data []byte) {
	if id == 0 || p.limited {
		return
	}
	p.used += len(data)
	if p.used > 4<<20 || len(p.contacts)+len(p.classes) >= 4096 {
		p.contacts, p.classes, p.limited = nil, nil, true
		return
	}
	if group == 4 {
		if flag != 0x80 || len(data) < 6 || data[0] != 0 {
			return
		}
		decoded := decodeMAUINames(data)
		if !bytes.HasSuffix(decoded, []byte{0xff, 0xff}) {
			return
		}
		name, fields := mauiListName(decoded)
		if name != "" && len(fields) == 0 {
			if p.classes == nil {
				p.classes = make(map[uint32]string)
			}
			if _, exists := p.classes[id]; exists {
				p.classes[id] = ""
			} else {
				p.classes[id] = name
			}
		}
		return
	}
	if flag != 0x81 && ((flag != 0 && flag != 0x80) || data[0] != 0) {
		return
	}
	if p.contacts == nil {
		p.contacts = make(map[uint32]*mauiContactFragments)
	}
	parts := p.contacts[id]
	if parts == nil {
		parts = &mauiContactFragments{}
		p.contacts[id] = parts
	}
	if flag == 0x81 {
		if len(parts.tails) == 8 {
			parts.conflict = true
			return
		}
		parts.tails = append(parts.tails, bytes.Clone(data))
		return
	}
	if parts.first != nil {
		parts.conflict = true
		return
	}
	parts.first, parts.final = bytes.Clone(data), flag == 0x80
}

func (p *mauiDirectoryProbe) preview() (*MAUIDirectoryPreview, map[uint32]MAUIContactPreview) {
	contacts := make(map[uint32]MAUIContactPreview)
	for id, parts := range p.contacts {
		if parts.conflict || len(parts.first) == 0 {
			continue
		}
		payload := parts.first
		if !parts.final {
			// A directory ID can also appear in short index frames marked
			// 0x81. Only a unique continuation with the terminal marker at
			// the assembled record offset can complete the first fragment.
			var continuation []byte
			for _, tail := range parts.tails {
				end := len(payload) + len(tail)
				penultimate := payload[len(payload)-1]
				if len(tail) >= 2 {
					penultimate = tail[len(tail)-2]
				}
				if penultimate^byte(end-2) != 0xff || tail[len(tail)-1]^byte(end-1) != 0xff {
					continue
				}
				if continuation != nil {
					continuation = nil
					break
				}
				continuation = tail
			}
			if continuation == nil {
				continue
			}
			payload = append(slices.Clone(payload), continuation...)
		}
		if contact, ok := mauiContactName(id, decodeMAUINames(payload)); ok {
			contacts[id] = contact
		}
	}
	preview := MAUIDirectoryPreview{Totals: make(map[string]int)}
	resolved := make(map[uint32]MAUIContactPreview, len(contacts))
	for _, contact := range contacts {
		if contact.Role == "job" && !mauiContactPath(&contact, contacts) {
			continue
		}
		resolved[contact.ID] = contact
		preview.Totals[contact.Role]++
		preview.Contacts = append(preview.Contacts, contact)
	}
	for id, name := range p.classes {
		if name != "" {
			preview.Classes = append(preview.Classes, MAUIClassPreview{ID: id, Name: name})
		}
	}
	if len(preview.Contacts)+len(preview.Classes) == 0 {
		return nil, nil
	}
	slices.SortFunc(preview.Contacts, func(a, b MAUIContactPreview) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(preview.Classes, func(a, b MAUIClassPreview) int { return cmp.Compare(a.ID, b.ID) })
	if len(preview.Classes) > 0 {
		preview.Totals["class"] = len(preview.Classes)
	}
	bytesShown, shown := 0, 0
	for _, contact := range preview.Contacts[:min(len(preview.Contacts), mauiDirectoryPreviewLimit)] {
		bytesShown += len(contact.Name)
		if bytesShown > mauiDirectoryPreviewBytes {
			break
		}
		shown++
	}
	preview.Contacts = preview.Contacts[:shown]
	preview.Classes = preview.Classes[:min(len(preview.Classes), mauiDirectoryPreviewLimit)]
	return &preview, resolved
}

func decodeMAUINames(encoded []byte) []byte {
	decoded := make([]byte, len(encoded))
	for i, b := range encoded {
		decoded[i] = b ^ byte(i)
	}
	return decoded
}

func mauiContactName(id uint32, body []byte) (MAUIContactPreview, bool) {
	contact := MAUIContactPreview{ID: id, Role: "customer"}
	if len(body) < 6 || body[0] != 0 || !bytes.HasSuffix(body, []byte{0xff, 0xff}) {
		return contact, false
	}
	fields := body[1 : len(body)-2]
	if bytes.HasPrefix(fields, []byte{0, 0}) && len(fields) >= 8 {
		switch binary.LittleEndian.Uint32(fields[2:]) {
		case 1, 0x201:
			contact.Role = "vendor"
		case 3:
			contact.Role = "payee"
		case 0x10:
			contact.Role = "job"
		default:
			return contact, false
		}
		fields = fields[6:]
	}
	// Field 1 carries 1 on some records of every role (Hamaty Bird Law P.A. and
	// Acrux Trust Inc in the DREIA backup). Its meaning is unverified.
	if bytes.HasPrefix(fields, []byte{1, 0, 1, 0}) {
		fields = fields[4:]
	}
	if !bytes.HasPrefix(fields, []byte{2, 0}) {
		return contact, false
	}
	end := bytes.IndexByte(fields[2:], 0)
	if end <= 0 {
		return contact, false
	}
	name := mauiText(fields[2 : 2+end])
	contact.Name = strings.TrimSpace(name)
	if contact.Role == "job" {
		rest := fields[3+end:]
		for i := 0; i+6 <= len(rest); i++ {
			if rest[i] == 0x1a && rest[i+1] == 0 && rest[i+4] == 0x1c && rest[i+5] == 0 {
				if contact.ParentID != 0 {
					return contact, false
				}
				contact.ParentID = binary.LittleEndian.Uint16(rest[i+2:])
			}
		}
		if contact.ParentID == 0 {
			return contact, false
		}
	}
	return contact, contact.Name != "" && !strings.ContainsAny(contact.Name, "\r\n\t")
}

func mauiContactPath(contact *MAUIContactPreview, contacts map[uint32]MAUIContactPreview) bool {
	var names [maxChartDepth]string
	start := len(names) - 1
	names[start] = contact.Name
	for parentID := contact.ParentID; parentID != 0; {
		parent, exists := contacts[uint32(parentID)]
		if !exists || start == 0 || (parent.Role != "customer" && parent.Role != "job") {
			return false
		}
		start--
		names[start] = parent.Name
		parentID = parent.ParentID
	}
	contact.Name = strings.Join(names[start:], ":")
	return true
}
