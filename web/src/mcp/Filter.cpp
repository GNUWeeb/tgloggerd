// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */
#include "mcp/Filter.hpp"

#include <gwmcp/Errors.hpp>

#include <cstdlib>
#include <ctime>
#include <string>

namespace tgweb::mcp::filter {

namespace {

using gwmcp::ToolError;

[[noreturn]] void fail(const std::string &msg)
{
	throw ToolError(msg);
}

bool csvHas(std::string_view csv, const std::string &v)
{
	size_t p = 0;
	while (p <= csv.size()) {
		const size_t c = csv.find(',', p);
		const size_t e = (c == std::string_view::npos) ? csv.size() : c;
		if (csv.substr(p, e - p) == v)
			return true;
		if (c == std::string_view::npos)
			break;
		p = c + 1;
	}
	return false;
}

/* Escape the caller's own % and _ so a LIKE means what they wrote. */
std::string likeEscape(const std::string &s)
{
	std::string out;
	out.reserve(s.size() + 8);
	for (char c : s) {
		if (c == '%' || c == '_' || c == '\\')
			out += '\\';
		out += c;
	}
	return out;
}

/*
 * telegram_*_messages.date is a unix BIGINT, but a caller thinks in dates. So
 * accept both: a bare integer passes through, an ISO-8601-ish string is
 * converted. Anything else is an error rather than a silent 0, because 0 is a
 * legitimate stored value (some messages genuinely have date = 0) and would
 * quietly match them.
 */
std::string toUnixSeconds(const nlohmann::json &v, bool *dayOnly = nullptr)
{
	if (dayOnly)
		*dayOnly = false;
	if (v.is_number_integer())
		return std::to_string(v.get<long long>());

	if (!v.is_string())
		fail("a date value must be a string like \"2026-01-31\" or "
		     "\"2026-01-31T12:00:00Z\", or an integer unix timestamp");

	std::string s = v.get<std::string>();
	if (s.size() > 32)
		fail("date value is too long");

	/* All digits: already a unix timestamp handed over as a string. */
	bool digits = !s.empty();
	for (char c : s) {
		if (c < '0' || c > '9') {
			digits = false;
			break;
		}
	}
	if (digits)
		return s;

	struct tm tm_v;
	memset(&tm_v, 0, sizeof(tm_v));
	const char *p = strptime(s.c_str(), "%Y-%m-%dT%H:%M:%S", &tm_v);
	if (!p)
		p = strptime(s.c_str(), "%Y-%m-%d %H:%M:%S", &tm_v);
	if (!p) {
		p = strptime(s.c_str(), "%Y-%m-%d", &tm_v);
		/* A plain date names a whole day; see endOfDay(). */
		if (p && dayOnly)
			*dayOnly = true;
	}
	if (!p)
		fail("could not parse date \"" + s +
		     "\"; use YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ");

	/* timegm, not mktime: stored timestamps are UTC. */
	time_t t = timegm(&tm_v);

	/*
	 * strptime hands back the first character it did not consume, and
	 * ignoring it meant "...T12:00:00+07:00" silently lost its offset:
	 * the client said one instant, the filter used another, seven hours
	 * away, with nothing to say so. Accept exactly what ISO-8601 can put
	 * there -- fractional seconds, 'Z', or a numeric offset, which is
	 * APPLIED -- and refuse anything else out loud.
	 */
	if (*p == '.') {
		p++;
		if (*p < '0' || *p > '9')
			fail("malformed fractional seconds in \"" + s + "\"");
		while (*p >= '0' && *p <= '9')
			p++;
	}
	if (*p == 'Z' || *p == 'z') {
		p++;
	} else if (*p == '+' || *p == '-') {
		const bool west = *p == '-';
		p++;
		if (p[0] < '0' || p[0] > '9' || p[1] < '0' || p[1] > '9')
			fail("malformed UTC offset in \"" + s + "\"");
		long off = ((p[0] - '0') * 10 + (p[1] - '0')) * 3600;
		p += 2;
		if (*p == ':')
			p++;
		if (p[0] >= '0' && p[0] <= '9') {
			if (p[1] < '0' || p[1] > '9')
				fail("malformed UTC offset in \"" + s + "\"");
			off += ((p[0] - '0') * 10 + (p[1] - '0')) * 60;
			p += 2;
		}
		/* +07:00 labels a wall clock AHEAD of UTC: subtract to get
		 * the UTC instant; a western offset adds. */
		t += west ? off : -off;
	}
	if (*p)
		fail("unrecognised trailing \"" + std::string(p) +
		     "\" in date \"" + s + "\"");
	return std::to_string((long long)t);
}

/*
 * A plain date (YYYY-MM-DD, no time) names a whole day, and a caller writing
 * "2026-01-01 to 2026-01-31" means to include the 31st. Parsed alone it is
 * that day's midnight, so as an upper bound it is moved to the day's last
 * second: every column it is compared with has second precision, and UTC
 * (or the fixed offset given) has no DST, so a day is always 86400 seconds.
 */
constexpr long long DAY_LAST = 86399;

std::string endOfDay(const std::string &start)
{
	return std::to_string(strtoll(start.c_str(), nullptr, 10) + DAY_LAST);
}

/*
 * Turn one JSON value into the string that will be bound. For a date field,
 * *dayOnly says whether it was a plain date.
 */
std::string bindValue(const Field &f, const nlohmann::json &v,
		      bool *dayOnly = nullptr)
{
	if (dayOnly)
		*dayOnly = false;
	if (v.is_null())
		fail("field \"" + std::string(f.key) + "\" needs a value");
	if (v.is_object() || v.is_array())
		fail("field \"" + std::string(f.key) +
		     "\" needs a scalar value");

	switch (f.type) {
	case FType::DateTs:
		return toUnixSeconds(v, dayOnly);
	case FType::Int: {
		if (v.is_number_integer())
			return std::to_string(v.get<long long>());
		if (!v.is_string())
			fail("field \"" + std::string(f.key) +
			     "\" needs an integer");
		const std::string s = v.get<std::string>();
		if (s.empty() || s.size() > 24)
			fail("field \"" + std::string(f.key) +
			     "\" needs an integer");
		for (size_t i = 0; i < s.size(); i++) {
			if (i == 0 && (s[i] == '-' || s[i] == '+'))
				continue;
			if (s[i] < '0' || s[i] > '9')
				fail("field \"" + std::string(f.key) +
				     "\" needs an integer, got \"" + s + "\"");
		}
		return s;
	}
	case FType::Bool:
	case FType::Presence:
	case FType::PresenceNull:
		if (v.is_boolean())
			return v.get<bool>() ? "1" : "0";
		if (v.is_number_integer())
			return v.get<long long>() ? "1" : "0";
		fail("field \"" + std::string(f.key) + "\" needs true or false");
	case FType::Enum: {
		if (!v.is_string())
			fail("field \"" + std::string(f.key) +
			     "\" needs one of: " + std::string(f.enumVals));
		const std::string s = v.get<std::string>();
		if (!csvHas(f.enumVals, s))
			fail("\"" + s + "\" is not valid for field \"" +
			     std::string(f.key) + "\"; expected one of: " +
			     std::string(f.enumVals));
		return s;
	}
	case FType::Text:
	case FType::FullText:
	default: {
		if (!v.is_string())
			fail("field \"" + std::string(f.key) +
			     "\" needs a string");
		const std::string s = v.get<std::string>();
		if (s.size() > MAX_VALUE_LEN)
			fail("value for \"" + std::string(f.key) +
			     "\" is too long (max " +
			     std::to_string(MAX_VALUE_LEN) + ")");
		return s;
	}
	}
}

/* A byte of a word as MySQL's full-text parser splits them: ASCII letters,
 * digits and _, and every byte of a multibyte character. */
bool ftWordByte(unsigned char c)
{
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
	       (c >= '0' && c <= '9') || c == '_' || c >= 0x80;
}

/*
 * Check a boolean-mode value against the full-text guards (Filter.hpp). A
 * word is a run of word bytes, and a word* directly followed by '*' is a
 * wildcard; a quoted phrase is one term, and the @N after it is skipped; the
 * operators + - ~ < > ( ) and anything else separate words. Splitting at
 * every other byte can only make a prefix shorter or add a term, so it errs
 * toward refusing.
 */
void checkMatch(const std::string &s)
{
	int terms = 0, wild = 0;
	size_t i = 0;
	while (i < s.size()) {
		const unsigned char c = s[i];
		if (c == '"') {
			const size_t e = s.find('"', i + 1);
			i = (e == std::string::npos) ? s.size() : e + 1;
			terms++;
		} else if (c == '@') {
			i++;
			while (i < s.size() && s[i] >= '0' && s[i] <= '9')
				i++;
		} else if (ftWordByte(c)) {
			size_t j = i;
			int chars = 0;
			while (j < s.size() && ftWordByte(s[j])) {
				/* Count characters, not bytes: skip the
				 * continuation bytes of UTF-8. */
				if ((s[j] & 0xC0) != 0x80)
					chars++;
				j++;
			}
			terms++;
			if (j < s.size() && s[j] == '*') {
				wild++;
				if (chars < MIN_WILD_PREFIX)
					fail("wildcard \"" + s.substr(i, j - i) +
					     "*\" is too short for \"match\"; put "
					     "at least " +
					     std::to_string(MIN_WILD_PREFIX) +
					     " characters before the *");
			}
			i = j;
		} else {
			i++;
		}
	}
	if (terms > MAX_MATCH_TERMS)
		fail("a \"match\" value takes at most " +
		     std::to_string(MAX_MATCH_TERMS) +
		     " terms, a repeated word or a quoted phrase counting "
		     "as one each");
	if (wild > MAX_MATCH_WILD)
		fail("a \"match\" value takes at most " +
		     std::to_string(MAX_MATCH_WILD) + " wildcard terms (word*)");
}

struct Ctx {
	const Schema             &schema;
	std::vector<std::string> &binds;
	int                       nodes = 0;
	int                       matches = 0;
	/* First fulltext condition seen; see Compiled::ftExpr. */
	std::string               ftExpr;
	std::string               ftValue;
	std::set<std::string>    &fields;
};

std::string compileNode(Ctx &ctx, const nlohmann::json &node, int depth);

std::string compileGroup(Ctx &ctx, const nlohmann::json &arr, int depth,
			 const char *joiner)
{
	if (!arr.is_array())
		fail(std::string("\"") + joiner + "\" needs an array of filters");
	if (arr.empty())
		fail(std::string("\"") + joiner + "\" needs at least one filter");

	std::string out = "(";
	bool first = true;
	for (const auto &child : arr) {
		if (!first)
			out += std::string(" ") + joiner + " ";
		out += compileNode(ctx, child, depth + 1);
		first = false;
	}
	out += ")";
	return out;
}

std::string compileLeaf(Ctx &ctx, const nlohmann::json &node)
{
	if (!node.contains("field") || !node["field"].is_string())
		fail("a filter needs a string \"field\"");

	const std::string key = node["field"].get<std::string>();
	const Field *f = ctx.schema.find(key);
	if (!f)
		fail("unknown field \"" + key + "\"");
	ctx.fields.insert(key);

	const std::string op = node.contains("op") && node["op"].is_string()
				       ? node["op"].get<std::string>()
				       : std::string("=");

	const std::string expr(f->expr);
	const bool hasValue = node.contains("value") && !node["value"].is_null();

	/* Fulltext is its own world: MATCH cannot be combined with LIKE or
	 * comparison, and the column is not usefully comparable otherwise. */
	if (f->type == FType::FullText) {
		if (op != "match")
			fail("field \"" + key +
			     "\" is a full-text field; the only operator is "
			     "\"match\"");
		if (!hasValue)
			fail("\"match\" needs a value");
		const std::string v = bindValue(*f, node["value"]);
		checkMatch(v);
		if (++ctx.matches > MAX_MATCHES)
			fail("a filter takes at most " +
			     std::to_string(MAX_MATCHES) +
			     " \"match\" conditions");
		ctx.binds.push_back(v);
		if (ctx.ftExpr.empty()) {
			ctx.ftExpr = expr;
			ctx.ftValue = v;
		}
		return "(MATCH(" + expr + ") AGAINST(? IN BOOLEAN MODE))";
	}
	if (op == "match")
		fail("field \"" + key + "\" does not support \"match\"");

	/* How this field spells a bound value; "?" unless it needs converting. */
	const std::string ph = f->valExpr.empty() ? std::string("?")
						  : std::string(f->valExpr);

	if (op == "is_null" || op == "is_not_null") {
		/*
		 * A 0-sentinel column has no NULL to test, so the same question
		 * -- did this ever happen? -- is asked of the value instead.
		 */
		if (f->type == FType::Presence)
			return op == "is_null" ? "(" + expr + " = 0)"
					       : "(" + expr + " <> 0)";
		return op == "is_null" ? "(" + expr + " IS NULL)"
				       : "(" + expr + " IS NOT NULL)";
	}

	if (!hasValue)
		fail("operator \"" + op + "\" on field \"" + key +
		     "\" needs a value");
	const nlohmann::json &v = node["value"];

	/*
	 * A presence field names a 0-sentinel column, not a boolean one, so
	 * `= true` must become `<> 0` rather than binding the literal 1 and
	 * comparing it against a raw timestamp -- which matches nothing and
	 * returns zero rows with no error to say why.
	 */
	if (f->type == FType::Presence && (op == "=" || op == "!=")) {
		const bool truthy = bindValue(*f, v) == "1";
		const bool wantPresent = (op == "=") == truthy;
		return wantPresent ? "(" + expr + " <> 0)" : "(" + expr + " = 0)";
	}

	/* The NULL-sentinel twin of the rewrite above. */
	if (f->type == FType::PresenceNull) {
		if (op != "=" && op != "!=")
			fail("field \"" + key + "\" is a flag; use = true, "
			     "= false, is_null or is_not_null");
		const bool truthy = bindValue(*f, v) == "1";
		const bool wantPresent = (op == "=") == truthy;
		return wantPresent ? "(" + expr + " IS NOT NULL)"
				   : "(" + expr + " IS NULL)";
	}

	if (op == "in") {
		if (!v.is_array() || v.empty())
			fail("\"in\" needs a non-empty array of values");
		if (v.size() > MAX_IN_ITEMS)
			fail("\"in\" accepts at most " +
			     std::to_string(MAX_IN_ITEMS) + " values");
		std::vector<std::string> vals;
		std::vector<bool> days;
		bool anyDay = false;
		for (const auto &e : v) {
			bool day = false;
			vals.push_back(bindValue(*f, e, &day));
			days.push_back(day);
			anyDay = anyDay || day;
		}
		/* A plain date is its whole day, so the list becomes ORed
		 * day ranges; without one it stays a plain IN. */
		std::string out = anyDay ? "(" : "(" + expr + " IN (";
		for (size_t i = 0; i < vals.size(); i++) {
			if (!anyDay) {
				out += i ? ", " + ph : ph;
				ctx.binds.push_back(vals[i]);
				continue;
			}
			if (i)
				out += " OR ";
			if (days[i]) {
				out += "(" + expr + " BETWEEN " + ph + " AND " +
				       ph + ")";
				ctx.binds.push_back(vals[i]);
				ctx.binds.push_back(endOfDay(vals[i]));
			} else {
				out += "(" + expr + " = " + ph + ")";
				ctx.binds.push_back(vals[i]);
			}
		}
		out += anyDay ? ")" : "))";
		return out;
	}

	if (op == "between") {
		if (!v.is_array() || v.size() != 2)
			fail("\"between\" needs an array of exactly two values");
		bool day = false;
		ctx.binds.push_back(bindValue(*f, v[0]));
		const std::string hi = bindValue(*f, v[1], &day);
		ctx.binds.push_back(day ? endOfDay(hi) : hi);
		return "(" + expr + " BETWEEN " + ph + " AND " + ph + ")";
	}

	static const struct {
		const char *op;
		const char *sql;
	} kCmp[] = {
		{ "=", "=" },   { "!=", "!=" }, { "<", "<" },
		{ ">", ">" },   { "<=", "<=" }, { ">=", ">=" },
	};
	for (const auto &c : kCmp) {
		if (op != c.op)
			continue;
		bool day = false;
		const std::string b = bindValue(*f, v, &day);
		if (!day) {
			ctx.binds.push_back(b);
			return "(" + expr + " " + c.sql + " " + ph + ")";
		}
		/*
		 * A plain date: = and != take the whole day, <= and > its
		 * last second; >= and < keep its midnight, already right.
		 */
		if (op == "=" || op == "!=") {
			ctx.binds.push_back(b);
			ctx.binds.push_back(endOfDay(b));
			return "(" + expr + (op == "=" ? " BETWEEN " : " NOT BETWEEN ") +
			       ph + " AND " + ph + ")";
		}
		ctx.binds.push_back(op == "<=" || op == ">" ? endOfDay(b) : b);
		return "(" + expr + " " + c.sql + " " + ph + ")";
	}

	if (op == "contains" || op == "not_contains" || op == "starts_with") {
		if (f->type != FType::Text)
			fail("operator \"" + op + "\" needs a text field; \"" +
			     key + "\" is not one");
		const std::string raw = bindValue(*f, v);
		if (op == "starts_with")
			ctx.binds.push_back(likeEscape(raw) + "%");
		else
			ctx.binds.push_back("%" + likeEscape(raw) + "%");
		const char *sqlOp = (op == "not_contains") ? "NOT LIKE" : "LIKE";
		return "(" + expr + " " + sqlOp + " ? ESCAPE '\\\\')";
	}

	fail("unknown operator \"" + op + "\" on field \"" + key + "\"");
}

std::string compileNode(Ctx &ctx, const nlohmann::json &node, int depth)
{
	if (depth > MAX_DEPTH)
		fail("filter is nested too deeply (max " +
		     std::to_string(MAX_DEPTH) + ")");
	if (++ctx.nodes > MAX_NODES)
		fail("filter has too many conditions (max " +
		     std::to_string(MAX_NODES) + ")");
	if (!node.is_object())
		fail("each filter must be a JSON object");

	const bool hasAnd = node.contains("and");
	const bool hasOr = node.contains("or");
	const bool hasNot = node.contains("not");
	const bool hasField = node.contains("field");

	const int forms = (hasAnd ? 1 : 0) + (hasOr ? 1 : 0) + (hasNot ? 1 : 0) +
			  (hasField ? 1 : 0);
	if (forms == 0)
		fail("a filter must be a condition (\"field\") or a group "
		     "(\"and\", \"or\", \"not\")");
	if (forms > 1)
		fail("a filter must be exactly one of \"field\", \"and\", "
		     "\"or\" or \"not\" -- not several at once");

	if (hasAnd)
		return compileGroup(ctx, node["and"], depth, "AND");
	if (hasOr)
		return compileGroup(ctx, node["or"], depth, "OR");
	if (hasNot) {
		/*
		 * A negated match is an exclusion, not a ranking: every row that
		 * survives it scores 0, so using it as the ORDER BY makes the
		 * sort a total tie -- rows come back in arbitrary order, and
		 * offset paging then repeats some and misses others. Restore the
		 * relevance term around the recursion so only a POSITIVE match
		 * can drive the ordering.
		 */
		const std::string savedExpr = ctx.ftExpr;
		const std::string savedValue = ctx.ftValue;
		std::string sql =
			"(NOT " + compileNode(ctx, node["not"], depth + 1) + ")";
		ctx.ftExpr = savedExpr;
		ctx.ftValue = savedValue;
		return sql;
	}
	return compileLeaf(ctx, node);
}

} /* namespace */

long long parseDate(const nlohmann::json &v)
{
	return strtoll(toUnixSeconds(v).c_str(), nullptr, 10);
}

long long parseEndDate(const nlohmann::json &v)
{
	bool day = false;
	const std::string s = toUnixSeconds(v, &day);
	return strtoll((day ? endOfDay(s) : s).c_str(), nullptr, 10);
}

const Field *Schema::find(const std::string &key) const
{
	for (size_t i = 0; i < nFields; i++) {
		if (fields[i].key == key)
			return &fields[i];
	}
	return nullptr;
}

Compiled compile(const Schema &schema, const nlohmann::json &node)
{
	Compiled out;
	if (node.is_null() || (node.is_object() && node.empty()))
		return out;

	Ctx ctx{ schema, out.binds, 0, 0, {}, {}, out.fields };
	out.sql = compileNode(ctx, node, 0);
	out.ftExpr = ctx.ftExpr;
	out.ftValue = ctx.ftValue;
	return out;
}

std::vector<std::string> operatorNames(void)
{
	return { "=",  "!=",       "<",            ">",
		 "<=", ">=",       "contains",     "not_contains",
		 "starts_with",     "in",           "between",
		 "is_null",         "is_not_null",  "match" };
}

std::string describeFields(const Schema &schema)
{
	std::string out;
	for (size_t i = 0; i < schema.nFields; i++) {
		const Field &f = schema.fields[i];
		out += "  ";
		out += f.key;
		out += " (";
		switch (f.type) {
		case FType::Int:      out += "integer"; break;
		case FType::Text:     out += "text"; break;
		case FType::FullText: out += "full-text, use op \"match\""; break;
		case FType::Enum:     out += "one of: ";
				      out += f.enumVals;
				      break;
		case FType::DateTs:   out += "date"; break;
		case FType::Bool:     out += "boolean"; break;
		case FType::Presence: out += "presence, use op is_null / "
					     "is_not_null";
				      break;
		case FType::PresenceNull:
				      out += "flag, use = true / = false";
				      break;
		}
		out += ")";
		if (!f.desc.empty()) {
			out += " -- ";
			out += f.desc;
		}
		out += "\n";
	}
	return out;
}

} /* namespace tgweb::mcp::filter */
