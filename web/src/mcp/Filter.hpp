// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#ifndef TGLOGGERD_WEB_MCP_FILTER_HPP
#define TGLOGGERD_WEB_MCP_FILTER_HPP

#include <nlohmann/json.hpp>

#include <cstddef>
#include <set>
#include <string>
#include <string_view>
#include <vector>

/*
 * A recursive filter grammar, compiled to parameterised SQL.
 *
 * The web UI's /v1/search takes a FLAT list of conditions joined by AND/OR with
 * MySQL precedence, which can express only DNF -- (a AND b) OR (c AND d) -- and
 * has no NOT at all. That is not enough for a caller writing arbitrary queries,
 * so this is a tree:
 *
 *   leaf    { "field": "text", "op": "match", "value": "kernel panic" }
 *   and     { "and": [ node, node, ... ] }
 *   or      { "or":  [ node, node, ... ] }
 *   not     { "not": node }
 *
 * Compilation emits fully parenthesised SQL, so precedence is explicit rather
 * than inherited from MySQL.
 *
 * Injection posture, identical to the existing search layer: `field` and `op`
 * are looked up in an allowlist and emitted as server constants; only `value`
 * reaches SQL, always as a bound parameter. An unknown field is an error that
 * names the key -- it is never concatenated.
 */
namespace tgweb::mcp::filter {

enum class FType {
	Int,      /* bound as-is, must parse as an integer */
	Text,     /* LIKE-able string */
	FullText, /* MATCH ... AGAINST; only the `match` operator applies */
	Enum,     /* must be one of `enumVals` */
	DateTs,   /* ISO-8601 or unix seconds in, unix seconds out */
	Bool,     /* true/false */
	/*
	 * A column that stores 0 to mean "never happened" -- edit_date is the
	 * one. NULL is not available there (the column is NOT NULL DEFAULT 0),
	 * so is_null / is_not_null are compiled to `= 0` / `<> 0` instead.
	 * That keeps the caller's mental model identical to a nullable column
	 * like deleted_at, and stays a range the index can use.
	 */
	Presence,
	/*
	 * The nullable twin: a column that stores NULL to mean "never
	 * happened" -- deleted_at is the one. `= true` / `= false` compile to
	 * IS NOT NULL / IS NULL, as do is_not_null / is_null; every other
	 * operator is refused. Without this the field sat on FType::Bool,
	 * where `= true` bound the literal '1' against a DATETIME and
	 * silently matched nothing.
	 */
	PresenceNull,
};

struct Field {
	std::string_view key;       /* what the caller writes */
	std::string_view expr;      /* the SQL left-hand side */
	FType            type;
	std::string_view enumVals;  /* CSV, for FType::Enum */
	std::string_view desc;      /* shown in the tool's inputSchema */

	/*
	 * How a bound value is spelled in the SQL, when "?" alone is not
	 * comparable with `expr`. deleted_at is a DATETIME while the caller
	 * writes a date or a unix timestamp, so it binds "FROM_UNIXTIME(?)":
	 * the conversion lands on the VALUE side, leaving the column bare and
	 * therefore still index-usable. Wrapping the column instead --
	 * UNIX_TIMESTAMP(m.deleted_at) >= ? -- would compile but could not use
	 * an index. Empty means plain "?".
	 */
	std::string_view valExpr;
};

struct Schema {
	const Field *fields;
	size_t       nFields;

	const Field *find(const std::string &key) const;
};

struct Compiled {
	/* A parenthesised boolean expression, or "" when no filter was given. */
	std::string              sql;
	std::vector<std::string> binds;

	/*
	 * The first full-text condition, when there is one.
	 *
	 * This exists because ordering a MATCH by date is a trap: MySQL cannot
	 * use the fulltext index for the sort, so it materialises and filesorts
	 * every hit -- on a 4.6M-row table a broad match times out. Ordering by
	 * relevance instead walks the index in order, so LIMIT stops early.
	 * The caller needs the expression and the search term to build that
	 * ORDER BY, and the term must be bound again there.
	 */
	std::string ftExpr;
	std::string ftValue;

	/* Every field a condition names, anywhere in the tree. */
	std::set<std::string> fields;

	bool hasFullText(void) const { return !ftExpr.empty(); }
	bool names(const std::string &key) const { return fields.count(key) != 0; }
};

/*
 * Guards. A filter arrives from a language model, so it may be arbitrarily
 * shaped by accident; these stop a pathological tree becoming a denial of
 * service before it reaches the database.
 */
constexpr int    MAX_DEPTH = 8;
constexpr int    MAX_NODES = 64;
constexpr size_t MAX_VALUE_LEN = 512;
constexpr size_t MAX_IN_ITEMS = 100;

/*
 * The full-text guards. MySQL does not stop the part of a boolean-mode search
 * that expands wildcard terms at the statement timeout, and that part grows
 * with how many index tokens the terms expand to, so unbounded terms and
 * short prefix wildcards make a match expensive whatever the limit. The
 * limits keep each match cheap, checked before the value is bound: few
 * wildcards, each with a prefix of at least MIN_WILD_PREFIX characters, few
 * terms (a repeat counts again), and few match conditions per filter.
 */
constexpr int MAX_MATCHES = 4;      /* match conditions per filter */
constexpr int MAX_MATCH_TERMS = 10; /* terms per value; a phrase is one */
constexpr int MAX_MATCH_WILD = 2;   /* word* terms per value */
constexpr int MIN_WILD_PREFIX = 3;  /* characters before the * */

/*
 * Compile `node` against `schema`. Throws gwmcp::ToolError with a message
 * written for the caller to read -- these are user errors, not bugs, and the
 * caller is a model that can correct itself if told what was wrong.
 *
 * A null or absent node compiles to an empty result, meaning "no filter".
 */
Compiled compile(const Schema &schema, const nlohmann::json &node);

/*
 * Parse a date the way a filter value is parsed: an ISO-8601 date or datetime,
 * or an integer unix timestamp (as a number or a string). Throws ToolError with
 * a readable message on anything else, so tools accepting a date range behave
 * identically to the same field inside a filter.
 */
long long parseDate(const nlohmann::json &v);

/*
 * parseDate for an upper bound. A plain date (YYYY-MM-DD, no time) names its
 * whole day, so it gives the day's last second, 23:59:59 in UTC (or in the
 * offset given); any other value is the instant it names. A filter's date
 * operators read a plain date the same way: <=, > and the upper value of
 * between take its last second, = and != the whole day.
 */
long long parseEndDate(const nlohmann::json &v);

/* The operator list, for documentation and inputSchema generation. */
std::vector<std::string> operatorNames(void);

/* A human-readable description of a schema's fields, for a tool description. */
std::string describeFields(const Schema &schema);

} /* namespace tgweb::mcp::filter */

#endif /* TGLOGGERD_WEB_MCP_FILTER_HPP */
