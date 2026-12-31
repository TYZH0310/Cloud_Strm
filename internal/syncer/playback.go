package syncer

// LookupStreamEntry resolves the original remote video referenced by a local
// .strm entry. The manifest is only replaced atomically after successful
// progress, so concurrent reads always observe a complete snapshot.
//
// This is intentionally read-only: playback lookups never scan the cloud or
// modify manifests and can be used independently of external playback gateways.
func LookupStreamEntry(dataDir, taskID, sourceRelPath string) (ManifestEntry, bool, error) {
	if err := ValidateRelativeRemotePath(sourceRelPath); err != nil {
		return ManifestEntry{}, false, err
	}
	m, err := loadManifest(manifestPath(dataDir, taskID), taskID)
	if err != nil {
		return ManifestEntry{}, false, err
	}
	for _, e := range m.Entries {
		if e.Kind == KindStrm && e.RemotePath == sourceRelPath && e.SourceFID != "" {
			return e, true, nil
		}
	}
	return ManifestEntry{}, false, nil
}
