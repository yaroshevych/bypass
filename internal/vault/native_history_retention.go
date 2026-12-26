package vault

import gok "github.com/tobischo/gokeepasslib/v3"

// nativeBinarySize returns a binary's content size using the same format-aware
// handling as AttachmentSizes. The KDBX 3 decoder may return its input buffer,
// so that branch works on and clears a private copy.
func nativeBinarySize(db *gok.Database, binary *gok.Binary) (int64, bool) {
	if binary == nil {
		return 0, false
	}
	if db.Header != nil && db.Header.IsKdbx4() {
		return int64(len(binary.Content)), true
	}
	cloned := *binary
	cloned.Content = append([]byte(nil), binary.Content...)
	decoded, err := cloned.GetContentBytes()
	if err != nil {
		clear(decoded)
		clear(cloned.Content)
		return 0, false
	}
	size := int64(len(decoded))
	clear(decoded)
	clear(cloned.Content)
	return size, true
}

const maxBinarySizeScanBytes = 256 << 20

func nativeHistorySnapshotSize(db *gok.Database, entry *gok.Entry, binarySizes map[int]int64, scanned *int64) (int64, error) {
	size := int64(len(entry.Tags) + len(entry.OverrideURL))
	for _, value := range entry.Values {
		size += int64(len(value.Key) + len(value.Value.Content))
	}
	for _, value := range entry.CustomData {
		size += int64(len(value.Key) + len(value.Value))
	}
	for _, association := range entry.AutoType.Associations {
		size += int64(len(association.Window) + len(association.KeystrokeSequence))
	}
	for _, ref := range entry.Binaries {
		binarySize, ok := binarySizes[ref.Value.ID]
		if !ok {
			var valid bool
			binarySize, valid = nativeBinarySize(db, ref.Find(db))
			if !valid {
				return 0, ErrWrite
			}
			*scanned += binarySize
			if *scanned > maxBinarySizeScanBytes {
				return 0, ErrWrite
			}
			binarySizes[ref.Value.ID] = binarySize
		}
		size += int64(len(ref.Name)) + binarySize
	}
	return size, nil
}

// trimNativeHistory scans newest-to-oldest and drops the first snapshot that
// fails either positive limit and every older snapshot. Negative limits are
// unlimited (also the default for omitted settings); an explicit zero disables history.
func trimNativeHistory(db *gok.Database, entry *gok.Entry) error {
	maxItems := db.Content.Meta.HistoryMaxItems
	maxSize := db.Content.Meta.HistoryMaxSize
	if maxItems == 0 || maxSize == 0 {
		for i := range entry.Histories {
			clear(entry.Histories[i].Entries)
		}
		entry.Histories = nil
		return nil
	}
	if maxItems < 0 && maxSize < 0 {
		return nil
	}

	binarySizes := make(map[int]int64)
	var keptItems, keptSize, scanned int64
	for historyIndex := len(entry.Histories) - 1; historyIndex >= 0; historyIndex-- {
		history := &entry.Histories[historyIndex]
		for entryIndex := len(history.Entries) - 1; entryIndex >= 0; entryIndex-- {
			if maxItems >= 0 && keptItems >= maxItems {
				trimNativeHistoryPrefix(entry, historyIndex, entryIndex)
				return nil
			}
			if maxSize >= 0 {
				size, err := nativeHistorySnapshotSize(db, &history.Entries[entryIndex], binarySizes, &scanned)
				if err != nil {
					return err
				}
				if keptSize+size > maxSize {
					trimNativeHistoryPrefix(entry, historyIndex, entryIndex)
					return nil
				}
				keptSize += size
			}
			keptItems++
		}
	}
	return nil
}

// trimNativeHistoryPrefix keeps history[historyIndex].Entries[entryIndex+1:]
// and all later history groups, clearing discarded entry structs first.
func trimNativeHistoryPrefix(entry *gok.Entry, historyIndex, entryIndex int) {
	for i := 0; i < historyIndex; i++ {
		clear(entry.Histories[i].Entries)
		entry.Histories[i] = gok.History{}
	}
	current := &entry.Histories[historyIndex]
	clear(current.Entries[:entryIndex+1])
	current.Entries = current.Entries[entryIndex+1:]
	entry.Histories = entry.Histories[historyIndex:]
}
