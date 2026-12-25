package gokeepasslib

func mustNewDatabase(options ...DatabaseOption) *Database {
	db, err := NewDatabase(options...)
	if err != nil {
		panic(err)
	}
	return db
}

func mustNewContent(options ...DBContentOption) *DBContent {
	content, err := NewContent(options...)
	if err != nil {
		panic(err)
	}
	return content
}

func mustNewRootData(options ...RootDataOption) *RootData {
	root, err := NewRootData(options...)
	if err != nil {
		panic(err)
	}
	return root
}

func mustNewEntry(options ...EntryOption) Entry {
	entry, err := NewEntry(options...)
	if err != nil {
		panic(err)
	}
	return entry
}

func mustNewGroup(options ...GroupOption) Group {
	group, err := NewGroup(options...)
	if err != nil {
		panic(err)
	}
	return group
}

func mustNewUUID() UUID {
	uuid, err := NewUUID()
	if err != nil {
		panic(err)
	}
	return uuid
}

func mustCloneEntry(entry Entry) Entry {
	clone, err := entry.Clone()
	if err != nil {
		panic(err)
	}
	return clone
}

func mustCloneGroup(group Group) Group {
	clone, err := group.Clone()
	if err != nil {
		panic(err)
	}
	return clone
}

func mustCloneHistory(history History) History {
	clone, err := history.Clone()
	if err != nil {
		panic(err)
	}
	return clone
}

const (
	password        = "Password"
	anotherPassword = "AnotherPassword"

	// examplePassword is the credential of the example files in tests/
	examplePassword = "abcdefg12345678"

	// interopPassword is the credential of the fixtures which were generated
	// with another implementation
	interopPassword = "123"

	encodedIcon = "iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9hAAAAAXNSR0IA" +
		"rs4c6QAAAARnQU1BAACxjwv8YQUAAAAgY0hSTQAAeiYAAICEAAD6AAAA" +
		"gOgAAHUwAADqYAAAOpgAABdwnLpRPAAAACZJREFUOE9jbGBo+M9ACQAZ" +
		"QAlmoEQz2PWjBoyGwWg6AGdCivMCAKxN4SAQ+6S+AAAAAElFTkSuQmCC"
	encodedIcon2 = "iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9hAAAAAXNSR0IA" +
		"rs4c6QAAAARnQU1BAACxjwv8YQUAAAAgY0hSTQAAeiYAAICEAAD6AAAA" +
		"gOgAAHUwAADqYAAAOpgAABdwnLpRPAAAACZJREFUOE9jbGBo+M9ACQAZ" +
		"QAlmoEQz2PWjBoyGwWg6AGdCivMCAKxN4SAQ+6S+AAAAAElFTkSuQmCC"
)
