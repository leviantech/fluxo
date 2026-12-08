// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package main

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/leviantech/fluxo"
	fluxorag "github.com/leviantech/fluxo/rag"
)

type User struct {
	ID   string
	Name string
	Team string
}

// doc is a document of the application's own store, tagged with the team
// allowed to read it.
type doc struct {
	ID      string
	Title   string
	Source  string
	Team    string
	Content string
}

// docs stands in for the application's store: a database table, a full-text
// index or a vector store, filled by the application's own ingestion.
var docs = []doc{
	{"s1", "Refund policy", "handbook/support/refunds.md", "support",
		"Customers can ask for a refund within 30 days of purchase. Refunds go back to the original payment method."},
	{"s2", "Escalation", "handbook/support/escalation.md", "support",
		"Escalate a ticket to the on-call engineer when a customer reports data loss or an outage."},
	{"s3", "Password reset", "handbook/support/password.md", "support",
		"A customer resets a password from the sign-in page. Support never asks for a password."},
	{"b1", "Invoice corrections", "handbook/billing/invoices.md", "billing",
		"An invoice is corrected with a credit note. Refund requests above the invoice total are rejected."},
	{"b2", "Payment retries", "handbook/billing/retries.md", "billing",
		"A failed card payment is retried after one, three and seven days before the account is paused."},
}

// teamSearch is the application's search: it only returns documents of the
// caller's team, scored by how many words of the query their content has.
type teamSearch struct{}

func (teamSearch) Retrieve(ctx context.Context, q fluxorag.Query) ([]fluxorag.Document, error) {
	// Who is asking comes from the context, set by Auth, never from q.
	user, ok := fluxo.AuthenticatedUser[*User](ctx)
	if !ok {
		return nil, fluxo.Unauthorized("sign in to search")
	}

	words := strings.Fields(strings.ToLower(q.Text))
	var found []fluxorag.Document
	for _, d := range docs {
		if d.Team != user.Team {
			continue
		}
		content := strings.ToLower(d.Content)
		score := 0
		for _, w := range words {
			if strings.Contains(content, w) {
				score++
			}
		}
		if score > 0 {
			found = append(found, fluxorag.Document{
				ID: d.ID, Title: d.Title, Source: d.Source, Content: d.Content, Score: float64(score),
			})
		}
	}
	slices.SortStableFunc(found, func(a, b fluxorag.Document) int { return cmp.Compare(b.Score, a.Score) })
	if len(found) > q.Limit {
		found = found[:q.Limit]
	}
	return found, nil
}

// searchDocs is the search as a Fluxo function. It is served over REST below;
// the same value becomes an agent tool or an MCP tool in one line each (they
// are comments here because this module does not import those modules):
//
//	tools := []fluxoagent.Tool{fluxoagent.ToolOf(searchDocs)} // in fluxoagent.Config.Tools
//	fluxomcp.Add(srv, searchDocs)                             // srv := fluxomcp.NewServer(...)
//
// Over MCP, srv needs a fluxomcp.WithContextFunc that sets the user with
// fluxo.WithAuthenticatedUser; otherwise teamSearch answers "sign in to
// search" to every MCP call.
var searchDocs = fluxorag.Define("search_docs", "Search the team handbook", teamSearch{})

type AuthHeader struct {
	Token string `header:"X-Token" validate:"required"`
}

// users maps demo tokens to users; a real application verifies a credential.
var users = map[string]*User{
	"ada-token": {ID: "u_1", Name: "Ada", Team: "support"},
	"bob-token": {ID: "u_2", Name: "Bob", Team: "billing"},
}

// Auth puts the user on the request's context.Context, where teamSearch reads it.
func Auth(ctx *fluxo.Context, req AuthHeader) error {
	user, ok := users[req.Token]
	if !ok {
		return fluxo.Unauthorized("invalid token. Hint: send X-Token: ada-token or bob-token")
	}
	ctx.SetAuthenticatedUser(user)
	return nil
}

func main() {
	app := fluxo.New().WithSwagger("Fluxo RAG Demo", "1.0.0")

	// JSON body on POST, query string on GET.
	app.POST("/search", fluxo.Middleware(Auth), fluxo.Serve(searchDocs))
	app.GET("/search", fluxo.Middleware(Auth), fluxo.Serve(searchDocs))

	fmt.Println("\n🚀 Fluxo RAG demo starting on :8080")
	fmt.Println(`  curl "http://localhost:8080/search?query=refund" -H "X-Token: ada-token"`)
	fmt.Println(`  curl "http://localhost:8080/search?query=refund" -H "X-Token: bob-token"`)
	fmt.Println(`  curl -X POST http://localhost:8080/search -H "X-Token: ada-token" -H "Content-Type: application/json" -d '{"query":"customer password","limit":1}'`)
	fmt.Println("  GET /docs - Swagger UI")

	if err := app.Start(":8080"); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}
