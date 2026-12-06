package backup

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const maxMAUIAccounts = 100_000

var ErrChartLimit = errors.New("MAUI chart exceeds inspection limits")

// MAUIAccount is an observed account record from a MAUI company file. The
// decoded type is the low five bits of the options field. The other bits are
// retained for comparison with native exports.
type MAUIAccount struct {
	ID       uint32
	ParentID uint16
	Number   string
	Name     string
	TypeCode uint8
	Options  uint32
	// ServiceChargeID and InterestID are the accounts QuickBooks remembers
	// for a bank account's reconciliation adjustments (fields 14 and 16).
	// Zero means none. They are not validated against the chart.
	ServiceChargeID uint16
	InterestID      uint16
}

// MAUIDiscovery describes lists and transaction records found in a bounded inspection.
type MAUIDiscovery struct {
	TermsCandidates         int
	PaymentMethodCandidates int
	Lists                   MAUIListPreview
	Directory               *MAUIDirectoryPreview
	DirectoryScanLimited    bool
	Journal                 *MAUIJournalPreview
	OpenBalances            *MAUIOpenBalances
	Inventory               *MAUIInventoryPreview
	TrialBalance            *MAUITrialBalance
	UnattributedFamilies    []MAUIFamilyCount
}

type mauiInspectionProbe struct {
	MAUIDiscovery
	termsLabel   bool
	paymentLabel bool
	families     [3]int
	directory    mauiDirectoryProbe
	journal      mauiJournalProbe
	inventory    mauiInventoryProbe
	trial        mauiTrialProbe
}

// ReadMAUIInspection reads the verified chart and probes candidate table
// framing during the same bounded pass. Only supported preview fields are retained.
func ReadMAUIInspection(ctx context.Context, src io.Reader, maxBytes int64) ([]MAUIAccount, MAUIDiscovery, error) {
	accounts, discovery, _, err := readMAUIInspection(ctx, src, maxBytes, false)
	return accounts, discovery, err
}

// ReadMAUIInspectionWithHistory also returns every transaction, read in the
// same pass. The history is nil when the backup has more transaction lines
// than the decoder holds. The inspection itself is still returned.
func ReadMAUIInspectionWithHistory(ctx context.Context, src io.Reader, maxBytes int64) ([]MAUIAccount, MAUIDiscovery, *MAUITransactionHistory, error) {
	return readMAUIInspection(ctx, src, maxBytes, true)
}

func readMAUIInspection(ctx context.Context, src io.Reader, maxBytes int64, withHistory bool) ([]MAUIAccount, MAUIDiscovery, *MAUITransactionHistory, error) {
	var probe mauiInspectionProbe
	probe.journal.inventory = &probe.inventory
	probe.journal.trial = &probe.trial
	accounts, err := readMAUIAccounts(ctx, src, maxBytes, &probe)
	if err != nil {
		return nil, MAUIDiscovery{}, nil, err
	}
	var history *MAUITransactionHistory
	if withHistory {
		// The history reads the same splits before the inspection finishes
		// them. It only joins fragments, which the inspection would do first.
		read, err := mauiHistory(ctx, &probe, accounts)
		switch {
		case errors.Is(err, ErrMAUIHistoryLimit):
		case err != nil:
			return nil, MAUIDiscovery{}, nil, err
		default:
			history = &read
		}
	}
	if !probe.termsLabel {
		probe.TermsCandidates = 0
		probe.Lists.Terms = nil
	}
	if !probe.paymentLabel {
		probe.PaymentMethodCandidates = 0
		probe.Lists.PaymentMethods = nil
	}
	var contacts map[uint32]MAUIContactPreview
	probe.Directory, contacts = probe.directory.preview()
	probe.DirectoryScanLimited = probe.directory.limited
	open := newMAUIOpenProbe(accounts, contacts)
	probe.Journal, err = probe.journal.finish(ctx, accounts, open)
	if err != nil {
		return nil, MAUIDiscovery{}, nil, err
	}
	if probe.Journal != nil {
		probe.OpenBalances, err = open.finish(ctx, probe.Journal, len(probe.journal.groups))
		if err != nil {
			return nil, MAUIDiscovery{}, nil, err
		}
	}
	probe.Inventory, err = probe.inventory.finish(ctx, accounts, &probe.journal)
	if err != nil {
		return nil, MAUIDiscovery{}, nil, err
	}
	if probe.Journal != nil {
		probe.TrialBalance, err = probe.trial.finish(ctx, accounts, &probe.journal, &probe.inventory)
		if err != nil {
			return nil, MAUIDiscovery{}, nil, err
		}
	}
	for i, group := range [...]uint16{1, 3, 16} {
		if group == 1 && probe.Directory != nil && len(probe.Directory.Contacts) != 0 {
			continue
		}
		if count := probe.families[i]; count != 0 {
			probe.UnattributedFamilies = append(probe.UnattributedFamilies, MAUIFamilyCount{Group: group, Records: count})
		}
	}
	return accounts, probe.MAUIDiscovery, history, nil
}

// ReadMAUIAccounts reads account records from the MAUI profile seen in the
// QuickBooks for Mac Windows-transfer backups. It streams the expanded QBW
// under a byte limit. These are source records for inspection and comparison.
// Two observed nameless placeholder slots are omitted. The remaining options
// are insufficient to infer active status without additional evidence.
func ReadMAUIAccounts(ctx context.Context, src io.Reader, maxBytes int64) ([]MAUIAccount, error) {
	return readMAUIAccounts(ctx, src, maxBytes, nil)
}

func readMAUIAccounts(ctx context.Context, src io.Reader, maxBytes int64, probe *mauiInspectionProbe) ([]MAUIAccount, error) {
	if maxBytes <= 0 {
		return nil, ErrInvalidLimits
	}
	if maxBytes < qbwBlockBytes {
		return nil, ErrExpandedLimit
	}
	var page [qbwBlockBytes]byte
	if err := readMAUIPage(ctx, src, page[:]); err != nil {
		return nil, err
	}
	declared := (int64(binary.LittleEndian.Uint32(page[qbwLengthOffset:])) + 1) * qbwBlockBytes
	if err := ValidateQBW(page[:], declared); err != nil {
		return nil, err
	}
	if declared > maxBytes {
		return nil, ErrExpandedLimit
	}
	accounts := make([]MAUIAccount, 0)
	seen := make(map[uint32]bool)
	for offset := int64(qbwBlockBytes); offset < declared; offset += qbwBlockBytes {
		if err := readMAUIPage(ctx, src, page[:]); err != nil {
			return nil, fmt.Errorf("MAUI block %d: %w", offset/qbwBlockBytes, err)
		}
		var err error
		accounts, err = appendMAUIAccounts(page[:], accounts, seen, probe)
		if err != nil {
			return nil, fmt.Errorf("MAUI block %d: %w", offset/qbwBlockBytes, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var extra [1]byte
	if n, err := io.ReadFull(src, extra[:]); n != 0 || err != io.EOF {
		if n != 0 {
			return nil, fmt.Errorf("MAUI payload exceeds declared length: %w", ErrCorrupt)
		}
		return nil, err
	}
	for _, account := range accounts {
		if account.ParentID != 0 && !seen[uint32(account.ParentID)] {
			return nil, fmt.Errorf("MAUI account %d has a missing parent: %w", account.ID, ErrCorrupt)
		}
	}
	return accounts, nil
}

func readMAUIPage(ctx context.Context, src io.Reader, page []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := io.ReadFull(src, page)
	return recordError(err)
}

func appendMAUIAccounts(page []byte, accounts []MAUIAccount, seen map[uint32]bool, probe *mauiInspectionProbe) ([]MAUIAccount, error) {
	const headerSize = 18
	count := int(binary.LittleEndian.Uint16(page[14:]))
	end := len(page) - int(binary.LittleEndian.Uint16(page[16:]))
	if count == 0 && (end == headerSize || bytes.Count(page, []byte{0}) == len(page)) {
		return accounts, nil
	}
	if end < headerSize || count > (end-headerSize)/4 {
		return nil, fmt.Errorf("invalid MAUI record count or free space: %w", ErrCorrupt)
	}
	pos := headerSize
	for range count {
		if pos >= end {
			return nil, fmt.Errorf("missing MAUI record: %w", ErrCorrupt)
		}
		next := pos + int(page[pos]) + 1
		if next-pos < 4 || next > end {
			return nil, fmt.Errorf("invalid MAUI record span: %w", ErrCorrupt)
		}
		row := page[pos:next]
		pos = next
		if probe != nil {
			probe.inventory.observe(row)
			probe.journal.observe(row)
		}
		if len(row) < 10 || row[1] != 1 {
			continue
		}
		group := binary.LittleEndian.Uint16(row[7:])
		if probe != nil && (group == 1 || group == 4) {
			probe.directory.observe(group, binary.LittleEndian.Uint32(row[3:]), row[2], row[9:])
		}
		if row[2] != 0x80 || row[9] != 0 {
			continue
		}
		if group != 2 {
			if probe != nil {
				probe.observeList(group, binary.LittleEndian.Uint32(row[3:]), row[9:])
			}
			continue
		}
		account, placeholder, err := decodeMAUIAccount(row)
		if err != nil {
			return nil, err
		}
		if placeholder {
			continue
		}
		if account.ID == 0 || seen[account.ID] {
			return nil, fmt.Errorf("invalid or duplicate MAUI account ID %d: %w", account.ID, ErrCorrupt)
		}
		if len(accounts) == maxMAUIAccounts {
			return nil, ErrChartLimit
		}
		seen[account.ID] = true
		accounts = append(accounts, account)
	}
	if pos != end {
		return nil, fmt.Errorf("MAUI record spans do not consume block: %w", ErrCorrupt)
	}
	return accounts, nil
}

func (p *mauiInspectionProbe) observeList(group uint16, id uint32, encoded []byte) {
	if len(encoded) < 5 || encoded[len(encoded)-2]^byte(len(encoded)-2) != 0xff ||
		encoded[len(encoded)-1]^byte(len(encoded)-1) != 0xff {
		return
	}
	// Count framing only for unattributed families. Their payloads may
	// contain unrelated records and are deliberately left opaque.
	switch group {
	case 1:
		p.families[0]++
		return
	case 3:
		p.families[1]++
		return
	case 16:
		p.families[2]++
		return
	case 5, 9:
	default:
		return
	}
	var scratch [247]byte
	payload := scratch[:len(encoded)]
	for i, b := range encoded {
		payload[i] = b ^ byte(i)
	}
	switch group {
	case 5:
		p.TermsCandidates++
		p.termsLabel = p.termsLabel || bytes.Contains(payload, []byte("Net 30\x00")) ||
			bytes.Contains(payload, []byte("Due on receipt\x00")) || bytes.Contains(payload, []byte("Due on Receipt\x00"))
		if row, ok := mauiTermPreview(id, payload); ok && len(p.Lists.Terms) < MAUIListPreviewLimit {
			p.Lists.Terms = append(p.Lists.Terms, row)
		}
	case 9:
		p.PaymentMethodCandidates++
		p.paymentLabel = p.paymentLabel || bytes.Contains(payload, []byte("Cash\x00")) ||
			bytes.Contains(payload, []byte("Check\x00"))
		name, fields := mauiListName(payload)
		if id != 0 && name != "" && len(fields) == 0 && len(p.Lists.PaymentMethods) < MAUIListPreviewLimit {
			p.Lists.PaymentMethods = append(p.Lists.PaymentMethods, MAUIPaymentMethodPreview{ID: id, Name: name})
		}
	}
}

func decodeMAUIAccount(row []byte) (MAUIAccount, bool, error) {
	account := MAUIAccount{ID: binary.LittleEndian.Uint32(row[3:])}
	var decoded [247]byte // One-byte record length, less the nine-byte prefix.
	payload := decoded[:len(row)-9]
	for i, b := range row[9:] {
		payload[i] = b ^ byte(i)
	}
	// Placeholder slots carry only the options flag and a two-byte counter
	// (observed values 1 and 2) and have no name.
	if len(payload) == 13 && bytes.HasPrefix(payload, []byte{0, 8, 0, 0, 0x80, 0, 0, 9, 0}) &&
		bytes.HasSuffix(payload, []byte{0xff, 0xff}) {
		return MAUIAccount{}, true, nil
	}
	if len(payload) < 3 || payload[0] != 0 || !bytes.Equal(payload[len(payload)-2:], []byte{0xff, 0xff}) {
		return MAUIAccount{}, false, fmt.Errorf("invalid MAUI account framing: %w", ErrCorrupt)
	}
	fields := payload[1 : len(payload)-2]
	var seen uint32
	for len(fields) >= 2 {
		field := binary.LittleEndian.Uint16(fields)
		fields = fields[2:]
		var size int
		switch field {
		case 0, 1, 10, 11, 12, 13:
			end := bytes.IndexByte(fields, 0)
			if end < 0 {
				return MAUIAccount{}, false, fmt.Errorf("unterminated MAUI account text: %w", ErrCorrupt)
			}
			size = end + 1
		case 3, 4, 5, 7, 9, 14, 16, 22:
			size = 2
		case 8, 15, 17, 28:
			size = 4
		case 2, 29:
			size = 6
		default:
			return MAUIAccount{}, false, fmt.Errorf("MAUI account field %d: %w", field, ErrUnsupportedQBW)
		}
		mask := uint32(1) << field
		if size > len(fields) || seen&mask != 0 {
			return MAUIAccount{}, false, fmt.Errorf("invalid MAUI account field %d: %w", field, ErrCorrupt)
		}
		seen |= mask
		switch field {
		case 0:
			account.Number = mauiText(fields[:size-1])
		case 1:
			account.Name = mauiText(fields[:size-1])
		case 7:
			account.ParentID = binary.LittleEndian.Uint16(fields)
		case 14:
			account.ServiceChargeID = binary.LittleEndian.Uint16(fields)
		case 16:
			account.InterestID = binary.LittleEndian.Uint16(fields)
		case 8:
			account.Options = binary.LittleEndian.Uint32(fields)
			account.TypeCode = uint8(account.Options & 0x1f)
		}
		fields = fields[size:]
	}
	if len(fields) != 0 || account.Name == "" {
		return MAUIAccount{}, false, fmt.Errorf("incomplete MAUI account record: %w", ErrCorrupt)
	}
	return account, false, nil
}
