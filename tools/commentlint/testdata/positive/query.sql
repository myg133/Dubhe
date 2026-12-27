SELECT '-- not a comment' AS a, "/* not a comment */" AS b, 'it''s # data' AS c
FROM logs
WHERE url = 'https://example.com//x';
