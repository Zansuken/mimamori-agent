package ship

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// The comments others left on a pull request (MIM-137, decision 0110): when each was published, and nothing else. They
// are counted, never read by the agent, sent, kept or logged.

// The comments on the code, and the reviews: a review without words is only the envelope of its comments.
const commentsQuery = `query($owner:String!,$name:String!,$number:Int!){viewer{login}repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(last:100){nodes{comments(last:50){nodes{publishedAt author{login}}}}}reviews(last:100){nodes{submittedAt bodyText author{login}}}}}}`

type commentAuthor struct{ Login string }

// CommentTimes says when each comment of someone else than gh's user was published.
func (g Gh) CommentTimes(ctx context.Context, dir, pull string) ([]time.Time, *Failure) {
	at, ok := readAddress(pull)
	if !ok {
		return nil, &Failure{Failed, "The pull request's address can't be read."}
	}
	out, said, err := g.run(ctx, dir, "", "api", "graphql", "--hostname", at.host, "-f", "owner="+at.owner, "-f", "name="+at.name,
		"-F", "number="+strconv.Itoa(at.number), "-f", "query="+commentsQuery)
	if err != nil {
		// What gh said may quote a comment: none of it is kept.
		failure := ghFailure(ctx, said, err)
		return nil, &Failure{Code: failure.Code}
	}
	var v struct {
		Data struct {
			Viewer     commentAuthor
			Repository struct {
				PullRequest *struct {
					ReviewThreads struct {
						Nodes []struct {
							Comments struct {
								Nodes []struct {
									PublishedAt string
									Author      commentAuthor
								}
							}
						}
					}
					Reviews struct {
						Nodes []struct {
							SubmittedAt, BodyText string
							Author                commentAuthor
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Data.Repository.PullRequest == nil || v.Data.Viewer.Login == "" {
		return nil, &Failure{Failed, "gh's answer can't be read"}
	}
	var times []time.Time
	add := func(published, author string) {
		if at, err := time.Parse(time.RFC3339, published); err == nil && !strings.EqualFold(author, v.Data.Viewer.Login) {
			times = append(times, at)
		}
	}
	p := v.Data.Repository.PullRequest
	for _, thread := range p.ReviewThreads.Nodes {
		for _, comment := range thread.Comments.Nodes {
			add(comment.PublishedAt, comment.Author.Login)
		}
	}
	for _, review := range p.Reviews.Nodes {
		if strings.TrimSpace(review.BodyText) != "" {
			add(review.SubmittedAt, review.Author.Login)
		}
	}
	return times, nil
}
