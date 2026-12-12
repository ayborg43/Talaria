package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"talaria/internal/gateway/chat"
	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/provider"
)

// projectStaffing proposes and hires projects' staff with the models set up here: the profiles that can be opened
// now, the chat's default first, each with what a work session on it is likely to cost, and the proposal asked of the
// default model with its cost counted to the project and held to the spending limits.
func projectStaffing(c *cli, agents *persona.Store, b *chat.Backends) *project.Staffing {
	st := &project.Staffing{Agents: agents}
	prices := usagePrices(c.cfg)
	if b != nil {
		st.Models = func() []project.Model {
			names := b.Names
			if b.List != nil {
				names = b.List()
			}
			names = slices.Clone(names)
			if i := slices.Index(names, b.Default); i > 0 {
				names = append([]string{b.Default}, slices.Delete(names, i, i+1)...)
			}
			var out []project.Model
			for _, name := range names {
				be, err := b.Open(name)
				if err != nil {
					continue
				}
				cost, priced := c.ledger.SessionCost(name, prices)
				m := project.Model{Name: name, About: be.Desc + modelNote(c.cfg, c.health, name), Session: cost, Priced: priced}
				if c.cfg.Profiles[name].Type == provider.TypePhone {
					m.NoTools = true
					m.About += ". The model on the person's phone: no tools, writes text only"
				}
				out = append(out, m)
			}
			return out
		}
	}
	st.Ask = func(ctx context.Context, p project.Project, prompt string) (string, error) {
		ctx = provider.WithLabel(ctx, provider.Label{Source: "staffing", Project: p.ID, Background: true})
		if c.spend != nil {
			if err := c.spend.Check(ctx); err != nil {
				return "", err
			}
		}
		prov, model := c.p, c.res.Model
		if b != nil {
			be, err := b.Open(b.Default)
			if err != nil {
				return "", err
			}
			prov, model = be.Provider, be.Model
		}
		if prov == nil {
			return "", errors.New("no model is set up")
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		msg, err := prov.Chat(ctx, provider.Request{Model: model, Messages: []provider.Message{{Role: provider.RoleUser, Content: prompt}}})
		if err != nil {
			return "", err
		}
		return msg.Content, nil
	}
	return st
}
