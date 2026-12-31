package store

import "context"

type FAQ struct {
	ID       int64  `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Keywords string `json:"keywords"`
}

// FAQInput is used to create and to patch. Nil fields keep their value.
type FAQInput struct {
	Question *string `json:"question"`
	Answer   *string `json:"answer"`
	Keywords *string `json:"keywords"`
}

// FAQReply answers a customer's question. Answer is nil when no saved FAQ fits
// well enough, and Suggestions holds other FAQs that share words with it.
type FAQReply struct {
	Answer      *FAQ  `json:"answer"`
	Suggestions []FAQ `json:"suggestions"`
}

const (
	faqCols = `id, question, answer, keywords`

	// minFAQScore is the share of a question, by word weight, that an FAQ must
	// cover to be given as the answer instead of as a suggestion.
	minFAQScore = 0.4
	// maxFAQMatches is the most FAQs in one reply, counting the answer.
	maxFAQMatches = 4
)

func (s *Store) ListFAQs(ctx context.Context, p Page) ([]FAQ, error) {
	return many[FAQ](ctx, s.db, `SELECT `+faqCols+` FROM faqs ORDER BY id LIMIT $1 OFFSET $2`, p.Limit, p.Offset)
}

func (s *Store) CreateFAQ(ctx context.Context, in FAQInput) (FAQ, error) {
	return one[FAQ](ctx, s.db, `INSERT INTO faqs (question, answer, keywords)
		VALUES ($1, $2, COALESCE($3, '')) RETURNING `+faqCols, in.Question, in.Answer, in.Keywords)
}

func (s *Store) UpdateFAQ(ctx context.Context, id int64, in FAQInput) (FAQ, error) {
	return one[FAQ](ctx, s.db, `UPDATE faqs SET question = COALESCE($2, question),
		answer = COALESCE($3, answer), keywords = COALESCE($4, keywords)
		WHERE id = $1 RETURNING `+faqCols, id, in.Question, in.Answer, in.Keywords)
}

func (s *Store) DeleteFAQ(ctx context.Context, id int64) error {
	_, err := one[FAQ](ctx, s.db, `DELETE FROM faqs WHERE id = $1 RETURNING `+faqCols, id)
	return err
}

// AskFAQ finds the saved FAQs closest to a question. Words that appear in many
// FAQs, such as "order", count for less than rare ones, such as "cancel". Ties
// go to the FAQ whose own question has the fewest other words.
func (s *Store) AskFAQ(ctx context.Context, question string) (FAQReply, error) {
	type match struct {
		FAQ
		Score float64
	}
	reply := FAQReply{Suggestions: []FAQ{}}
	matches, err := many[match](ctx, s.db, `
		WITH words AS (
			SELECT word, ln(1 + (SELECT count(*) FROM faqs)::float8 /
				greatest(1, (SELECT count(*) FROM faqs WHERE word = ANY (terms)))) AS weight
			FROM unnest(tsvector_to_array(to_tsvector('english', $1))) AS word
		)
		SELECT `+faqCols+`, sum(weight) / (SELECT sum(weight) FROM words) AS score
		FROM faqs JOIN words ON word = ANY (terms)
		GROUP BY id
		ORDER BY score DESC, length(to_tsvector('english', question)), id
		LIMIT $2`, question, maxFAQMatches)
	if err != nil {
		return reply, err
	}
	for i, m := range matches {
		if i == 0 && m.Score >= minFAQScore {
			reply.Answer = &m.FAQ
		} else {
			reply.Suggestions = append(reply.Suggestions, m.FAQ)
		}
	}
	return reply, nil
}
