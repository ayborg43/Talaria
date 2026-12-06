package app

import "testing"

// Only a conversation with a person in it, who can say yes to saving, is ever reminded to offer a skill.
func TestOnlyAConversationWithAPersonInItMayOfferASkill(t *testing.T) {
	rt := Open(Config{Home: t.TempDir()})
	defer rt.Close()
	yes := func(string, string) bool { return true }
	for name, c := range map[string]struct {
		o    AgentOptions
		want int
	}{
		"a chat":             {AgentOptions{ChatID: 5, Approve: yes}, skillOfferAfter},
		"the command line":   {AgentOptions{Approve: yes}, skillOfferAfter},
		"a chat nobody asks": {AgentOptions{ChatID: 5}, 0},
		"a scheduled job":    {AgentOptions{ChatID: 5, Approve: yes, Origin: "job"}, 0},
		"a watch":            {AgentOptions{Approve: yes, Origin: "watch"}, 0},
	} {
		if got := rt.NewAgent(c.o).OfferSkillAfter; got != c.want {
			t.Errorf("%s: OfferSkillAfter = %d, want %d", name, got, c.want)
		}
	}
}
