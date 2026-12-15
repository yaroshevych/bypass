package gokeepasslib

// Set absent history settings to a sentinel before XML unmarshalling. XML
// values that are explicitly zero overwrite this sentinel.
func initializeHistoryLimits(content *DBContent) {
	content.Meta = &MetaData{HistoryMaxItems: -1, HistoryMaxSize: -1}
}
