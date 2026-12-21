package project

// ParsedSymbol.Key/ParentKey refer to deterministic snapshot-local identities,
// never fabricated database auto-increment IDs.
type ParsedSymbol struct {
	Key, ParentKey string
	Symbol         Symbol
}
type ParsedFile struct {
	FileID uint64
	Status ParseStatus
}
type StaticReference struct {
	FileID                                 uint64
	SourceKey, TargetKey, TargetText, Kind string
	ByteSpan
	Resolution Resolution
}
type ParseDiagnostic struct {
	FileID   uint64
	Offset   int
	Category string
}
type ParseStats struct {
	IncludedFiles, GoFiles, ASTFiles, SyntaxFallback, TextFallback, ExcludedFiles, Symbols int
	SymbolKinds                                                                            map[string]int
	References, Exact, Candidate, Unresolved                                               int
	TypesComplete, TypesPartial, TypesIncomplete                                           int
}
type ParseResult struct {
	ManifestHash Hash
	Profile      string
	Files        []ParsedFile
	Symbols      []ParsedSymbol
	References   []StaticReference // deterministic intermediate results, not stored as Occurrences
	Stats        ParseStats
	Diagnostics  []ParseDiagnostic // categories/physical offsets only; no source or raw errors
}
type ParseReceipt struct {
	SymbolIDs map[string]uint64
	Reused    bool
}
