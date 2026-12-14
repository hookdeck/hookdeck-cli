package cmd

import "testing"

// The shared help builders pick "a" or "an" from the resource name, so a
// vowel-initial resource such as "issue trigger" reads correctly and a
// consonant-initial one is unchanged.
func TestShortHelpArticle(t *testing.T) {
	cases := map[string]string{
		ShortDelete(ResourceIssueTrigger):     "Delete an issue trigger",
		ShortDisable(ResourceIssueTrigger):    "Disable an issue trigger",
		ShortEnable(ResourceIssueTrigger):     "Enable an issue trigger",
		ShortUpdate(ResourceIssueTrigger):     "Update an issue trigger by ID",
		ShortUpsert(ResourceIssueTrigger):     "Create or update an issue trigger by name",
		LongDeleteIntro(ResourceIssueTrigger): "Delete an issue trigger.",
		LongGetIntro(ResourceIssueTrigger):    "Get detailed information about a specific issue trigger.\n\nYou can specify either an issue trigger ID or name.",
		ShortDelete(ResourceSource):           "Delete a source",
		ShortUpsert(ResourceConnection):       "Create or update a connection by name",
		ShortUpdate(ResourceDestination):      "Update a destination by ID",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
