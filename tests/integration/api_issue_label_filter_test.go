// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

// TestAPIListIssuesFilterByOrgOrUnknownLabel reproduces the ticket's table: an organization label
// only matches the issue that actually has it, a repository label keeps working, and a name that
// does not exist anywhere must not fall back to returning every issue.
func TestAPIListIssuesFilterByOrgOrUnknownLabel(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// repo3 is owned by org3 (see models/fixtures/repository.yml / label.yml):
	// label id 10 ("repo3label1") is a repository label, label id 3 ("orglabel3") is an organization label.
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	assert.True(t, owner.IsOrganization())

	// user2 has write collaboration on repo3 (models/fixtures/collaboration.yml).
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	repoLabel := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 10})
	orgLabel := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 3})

	newIssue := func(index int64, name string) *issues_model.Issue {
		issue := &issues_model.Issue{
			RepoID:   repo.ID,
			Index:    index,
			PosterID: user2.ID,
			Title:    name,
			Content:  name,
			IsPull:   false,
		}
		assert.NoError(t, db.Insert(t.Context(), issue))
		return issue
	}

	issueWithOrgLabel := newIssue(1001, "has the organization label")
	issueWithRepoLabel := newIssue(1002, "has the repository label")
	issueWithNoLabelC := newIssue(1003, "has no label c")
	issueWithNoLabelD := newIssue(1004, "has no label d")

	assert.NoError(t, db.Insert(t.Context(), &issues_model.IssueLabel{IssueID: issueWithOrgLabel.ID, LabelID: orgLabel.ID}))
	assert.NoError(t, db.Insert(t.Context(), &issues_model.IssueLabel{IssueID: issueWithRepoLabel.ID, LabelID: repoLabel.ID}))

	defer func() {
		for _, issue := range []*issues_model.Issue{issueWithOrgLabel, issueWithRepoLabel, issueWithNoLabelC, issueWithNoLabelD} {
			_, err := db.DeleteByBean(t.Context(), &issues_model.IssueLabel{IssueID: issue.ID})
			assert.NoError(t, err)
			_, err = db.DeleteByBean(t.Context(), issue)
			assert.NoError(t, err)
		}
	}()

	session := loginUser(t, user2.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadIssue)
	link, _ := url.Parse(fmt.Sprintf("/api/v1/repos/%s/%s/issues", owner.Name, repo.Name))

	requestIssueIDs := func(labels string) []int64 {
		link.RawQuery = url.Values{"type": {"issues"}, "state": {"all"}, "labels": {labels}}.Encode()
		resp := MakeRequest(t, NewRequest(t, "GET", link.String()).AddTokenAuth(token), http.StatusOK)
		var ids []int64
		for _, apiIssue := range DecodeJSON(t, resp, []*api.Issue{}) {
			ids = append(ids, apiIssue.ID)
		}
		return ids
	}

	// a repository label still only returns the issue that has it.
	assert.ElementsMatch(t, []int64{issueWithRepoLabel.ID}, requestIssueIDs("repo3label1"))

	// an organization label must only return the issue that has it, not every issue.
	assert.ElementsMatch(t, []int64{issueWithOrgLabel.ID}, requestIssueIDs("orglabel3"))

	// a name that matches no label at all (repo or org) returns an empty list, not every issue.
	assert.Empty(t, requestIssueIDs("does-not-exist"))
}

// TestAPIListIssuesFilterRepoLabelNameCollidingWithOrgLabel covers the ticket's "filtering by a
// repository label works as before" promise for the case where an organization label happens to
// share its name with the repository label: an issue that only carries the repository-scoped
// label must still match, it must not be required to also carry the unrelated org-scoped label.
func TestAPIListIssuesFilterRepoLabelNameCollidingWithOrgLabel(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	assert.True(t, owner.IsOrganization())

	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repoLabel := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 10}) // repo3label1

	collidingOrgLabel := &issues_model.Label{OrgID: owner.ID, Name: repoLabel.Name, Color: "#abcdef"}
	assert.NoError(t, issues_model.NewLabel(t.Context(), collidingOrgLabel))
	defer func() {
		_, err := db.DeleteByBean(t.Context(), collidingOrgLabel)
		assert.NoError(t, err)
	}()

	issue := &issues_model.Issue{
		RepoID:   repo.ID,
		Index:    1005,
		PosterID: user2.ID,
		Title:    "repo label only, name collides with an org label",
		Content:  "repo label only, name collides with an org label",
		IsPull:   false,
	}
	assert.NoError(t, db.Insert(t.Context(), issue))
	assert.NoError(t, db.Insert(t.Context(), &issues_model.IssueLabel{IssueID: issue.ID, LabelID: repoLabel.ID}))
	defer func() {
		_, err := db.DeleteByBean(t.Context(), &issues_model.IssueLabel{IssueID: issue.ID})
		assert.NoError(t, err)
		_, err = db.DeleteByBean(t.Context(), issue)
		assert.NoError(t, err)
	}()

	session := loginUser(t, user2.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadIssue)
	link, _ := url.Parse(fmt.Sprintf("/api/v1/repos/%s/%s/issues", owner.Name, repo.Name))
	link.RawQuery = url.Values{"type": {"issues"}, "state": {"all"}, "labels": {repoLabel.Name}}.Encode()
	resp := MakeRequest(t, NewRequest(t, "GET", link.String()).AddTokenAuth(token), http.StatusOK)

	var ids []int64
	for _, apiIssue := range DecodeJSON(t, resp, []*api.Issue{}) {
		ids = append(ids, apiIssue.ID)
	}
	assert.Contains(t, ids, issue.ID, "an issue with only the repository-scoped label must still match, even though an organization label shares its name")
}
