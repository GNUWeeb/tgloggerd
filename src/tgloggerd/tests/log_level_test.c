// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * log_level_test -- the logger writes a line only when its level is at or
 * above the handle's level (pr_debug is dropped at PR_LOG_INFO), and
 * pr_set_log_level changes that at run time.
 *
 *   cmake --build build --target log_level_test && build/log_level_test
 */
#include <tgloggerd/helpers/log.h>

#include <stdio.h>
#include <string.h>

static int failures;

#define CHECK(cond, what)                                               \
	do {                                                            \
		if (!(cond)) {                                          \
			printf("  FAIL: %s\n", (what));                 \
			failures++;                                     \
		} else {                                                \
			printf("  ok:   %s\n", (what));                 \
		}                                                       \
	} while (0)

/* Log one line per level at @level and return what was written. */
static void run(int level, char *out, size_t out_size)
{
	FILE *fp = tmpfile();
	log_hd_t *h = pr_create_from_fp(fp, level, false);
	size_t n;

	pr_error(h, "e-line");
	pr_warn(h, "w-line");
	pr_info(h, "i-line");
	pr_debug(h, "d-line");
	fflush(fp);
	rewind(fp);
	n = fread(out, 1, out_size - 1, fp);
	out[n] = '\0';
	pr_free(h);
	fclose(fp);
}

int main(void)
{
	char out[4096];

	run(PR_LOG_INFO, out, sizeof(out));
	CHECK(strstr(out, "e-line") && strstr(out, "w-line") && strstr(out, "i-line"),
	      "info: error, warning and info lines are written");
	CHECK(!strstr(out, "d-line"), "info: debug lines are dropped");

	run(PR_LOG_ERROR, out, sizeof(out));
	CHECK(strstr(out, "e-line") && !strstr(out, "w-line") && !strstr(out, "i-line")
	      && !strstr(out, "d-line"), "error: only error lines are written");

	run(PR_LOG_DEBUG, out, sizeof(out));
	CHECK(strstr(out, "d-line") != NULL, "debug: debug lines are written");

	{
		FILE *fp = tmpfile();
		log_hd_t *h = pr_create_from_fp(fp, PR_LOG_INFO, false);
		size_t n;

		pr_set_log_level(h, PR_LOG_DEBUG);
		pr_debug(h, "late-debug");
		fflush(fp);
		rewind(fp);
		n = fread(out, 1, sizeof(out) - 1, fp);
		out[n] = '\0';
		CHECK(strstr(out, "late-debug") != NULL, "pr_set_log_level raises the level");
		pr_free(h);
		fclose(fp);
	}

	if (failures) {
		printf("%d check(s) failed\n", failures);
		return 1;
	}
	printf("all checks passed\n");
	return 0;
}
