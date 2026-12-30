CREATE TABLE faqs (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    question text NOT NULL,
    answer   text NOT NULL,
    keywords text NOT NULL DEFAULT '', -- other words customers use for the same thing
    -- Stemmed words of the question and keywords, which customer questions are matched against.
    terms    text[] NOT NULL GENERATED ALWAYS AS
        (tsvector_to_array(to_tsvector('english', question || ' ' || keywords))) STORED
);
