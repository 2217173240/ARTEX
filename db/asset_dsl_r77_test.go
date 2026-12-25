package db

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildDSLTechnologyExclusionAndLiteralEscaping(t *testing.T) {
	cases := []struct {
		dsl      string
		wantSQL  string
		wantArgs []any
	}{
		{
			dsl:      "technology!=nginx",
			wantSQL:  "NOT EXISTS (SELECT 1 FROM unnest(technologies) t(v) WHERE v ILIKE $1)",
			wantArgs: []any{"%nginx%"},
		},
		{
			dsl:      "technology==nginx",
			wantSQL:  "$1 = ANY(technologies)",
			wantArgs: []any{"nginx"},
		},
		{
			dsl:      `url=a_b`,
			wantSQL:  "url ILIKE $1",
			wantArgs: []any{`%a\_b%`},
		},
		{
			dsl:      `title="100%"`,
			wantSQL:  "page_title ILIKE $1",
			wantArgs: []any{`%100\%%`},
		},
		{
			dsl:      `title!="100%"`,
			wantSQL:  "(page_title IS NULL OR page_title NOT ILIKE $1)",
			wantArgs: []any{`%100\%%`},
		},
		{
			dsl:      `title=":\\t"`,
			wantSQL:  "page_title ILIKE $1",
			wantArgs: []any{`%:\\t%`},
		},
		{
			dsl:      `technology=my_app`,
			wantSQL:  "EXISTS (SELECT 1 FROM unnest(technologies) t(v) WHERE v ILIKE $1)",
			wantArgs: []any{`%my\_app%`},
		},
		{
			dsl:      `technology!=my_app`,
			wantSQL:  "NOT EXISTS (SELECT 1 FROM unnest(technologies) t(v) WHERE v ILIKE $1)",
			wantArgs: []any{`%my\_app%`},
		},
		{
			dsl:      `"my_app"`,
			wantSQL:  "(domain ILIKE $1 OR root_domain ILIKE $1 OR ip ILIKE $1 OR url ILIKE $1 OR page_title ILIKE $1 OR icp ILIKE $1 OR service_name ILIKE $1 OR app_name ILIKE $1 OR app_description ILIKE $1 OR EXISTS (SELECT 1 FROM unnest(technologies) t(v) WHERE v ILIKE $1) OR EXISTS (SELECT 1 FROM unnest(bound_domains) t(v) WHERE v ILIKE $1))",
			wantArgs: []any{`%my\_app%`},
		},
	}
	for _, tc := range cases {
		node, err := ParseDSL(tc.dsl)
		if err != nil {
			t.Fatalf("ParseDSL(%q): %v", tc.dsl, err)
		}
		sql, args, err := buildDSLWhere(node)
		if err != nil {
			t.Fatalf("buildDSLWhere(%q): %v", tc.dsl, err)
		}
		if sql != tc.wantSQL {
			t.Errorf("buildDSLWhere(%q) sql = %q, want %q", tc.dsl, sql, tc.wantSQL)
		}
		if !reflect.DeepEqual(args, tc.wantArgs) {
			t.Errorf("buildDSLWhere(%q) args = %#v, want %#v", tc.dsl, args, tc.wantArgs)
		}
	}
}

// port and status_code are INTEGER columns, so a value outside 32 bits must be
// rejected while the DSL is compiled, not by the database when the query runs.
func TestValidateDSLRejectsNumericValuesOutsideInt32(t *testing.T) {
	for _, field := range []string{"port", "status_code", "status"} {
		for _, op := range []string{"=", "==", "!=", ">", ">=", "<", "<="} {
			for _, value := range []string{"2147483647", "-2147483648"} {
				dsl := field + op + value
				if err := ValidateDSL(dsl); err != nil {
					t.Errorf("%s: %v, want it accepted", dsl, err)
				}
			}
			for _, value := range []string{"2147483648", "-2147483649", "99999999999999999999"} {
				dsl := field + op + value
				want := "field " + field + " value out of range: " + value
				if err := ValidateDSL(dsl); err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Errorf("%s: got %v, want prefix %q", dsl, err, want)
				}
			}
		}
	}
}

// A value that is not an integer keeps its own message, even when it starts with
// more digits than 32 bits hold. company_id and task_id are BIGINT columns and
// take the whole 64-bit range.
func TestValidateDSLIntegerMessagesAndBigintFields(t *testing.T) {
	for _, value := range []string{"abc", "1.5", "99999999999x"} {
		err := ValidateDSL("port=" + value)
		if err == nil || strings.Contains(err.Error(), "out of range") || !strings.Contains(err.Error(), value) {
			t.Errorf("port=%s: got %v, want non-integer error mentioning %q", value, err, value)
		}
	}
	for _, dsl := range []string{"company_id=9223372036854775807", "task_id=2147483648"} {
		if err := ValidateDSL(dsl); err != nil {
			t.Errorf("%s: %v, want it accepted", dsl, err)
		}
	}
}

// technology!=value must remove exactly the assets technology=value finds, as
// != does on the text fields. Fingerprints carry versions and vary in case.
func TestQueryDSLTechnologyExclusionIsFuzzy(t *testing.T) {
	d, assets, _ := testSetup(t)

	marker := fmt.Sprintf("tech%d.invalid", time.Now().UnixNano())
	insert := func(host string, tech []string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO assets(type,url,service_type,domain,root_domain,technologies,last_seen)
			VALUES ('service',$1,'http',$2,$2,$3::text[],now()) RETURNING id`,
			"http://"+host+"."+marker+"/", host+"."+marker, tech).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id) })
		return id
	}
	nginx := insert("nginx", []string{"PHP", "Nginx:1.18.0"})
	apache := insert("apache", []string{"Apache HTTP Server:2.4.57"})
	unknown := insert("unknown", []string{})

	for _, c := range []struct {
		clause string
		want   []int64
	}{
		{"technology=nginx", []int64{nginx}},
		{"technology!=nginx", []int64{apache, unknown}},
		{"technology!=nginx AND technology!=apache", []int64{unknown}},
		{"technology==nginx", []int64{}},
		{"tech!=Nginx:1.18.0", []int64{apache, unknown}},
	} {
		got, err := assets.QueryDSL("domain="+marker+" AND "+c.clause, "service", 0, 50, 0)
		if err != nil {
			t.Fatalf("%s: %v", c.clause, err)
		}
		ids := []int64{}
		for _, a := range got {
			ids = append(ids, a.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, c.want) {
			t.Errorf("%s: got assets %v, want %v", c.clause, ids, c.want)
		}
	}
}

// The extremes ValidateDSL accepts must also run in the database, on both query
// paths, and the agents' scoped path must report the same range error.
func TestQueryDSLNumericValuesAtInt32Limits(t *testing.T) {
	d, assets, _ := testSetup(t)

	marker := fmt.Sprintf("int4%d.invalid", time.Now().UnixNano())
	var id int64
	if err := d.QueryRow(`INSERT INTO assets(type,url,service_type,domain,root_domain,status_code,last_seen)
		VALUES ('service',$1,'http',$2,$2,2147483647,now()) RETURNING id`, "http://"+marker+"/", marker).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id) })

	for clause, want := range map[string]int{
		"status_code==2147483647":  1,
		"status>-2147483648":       1,
		"status_code<=-2147483648": 0,
		"port=2147483647":          0,
		"port!=-2147483648":        1,
	} {
		dsl := "domain=" + marker + " AND " + clause
		got, err := assets.QueryDSL(dsl, "service", 0, 50, 0)
		if err != nil {
			t.Fatalf("%s: %v", dsl, err)
		}
		n, err := assets.CountDSL(dsl, "service", 0)
		if err != nil {
			t.Fatalf("%s: %v", dsl, err)
		}
		if len(got) != want || n != want {
			t.Errorf("%s: got %d assets, count %d, want %d", dsl, len(got), n, want)
		}
	}

	_, err := assets.QueryDSLInScope("port=2147483648", "", 1, 50, 0)
	if err == nil || !strings.Contains(err.Error(), "value out of range") {
		t.Errorf("QueryDSLInScope: got %v, want a range error", err)
	}
}

// %, _ and \ in a search value are text, not wildcards or escapes.
func TestQueryDSLMatchesValuesLiterally(t *testing.T) {
	d, assets, _ := testSetup(t)

	marker := fmt.Sprintf("lit%d.invalid", time.Now().UnixNano())
	insert := func(path, title string, tech []string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO assets(type,url,service_type,domain,root_domain,page_title,technologies,last_seen)
			VALUES ('service',$1,'http',$2,$2,$3,$4::text[],now()) RETURNING id`,
			"http://"+marker+"/"+path, marker, title, tech).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id) })
		return id
	}
	literal := insert("a_b", `100% C:\temp`, []string{"my_app"})
	other := insert("axb", "1000 C:temp", []string{"myXapp"})

	for _, c := range []struct {
		clause string
		want   []int64
	}{
		{`url=a_b`, []int64{literal}},
		{`title="100%"`, []int64{literal}},
		{`title=":\\t"`, []int64{literal}},
		{`title!="100%"`, []int64{other}},
		{`technology=my_app`, []int64{literal}},
		{`technology!=my_app`, []int64{other}},
		{`"my_app"`, []int64{literal}},
	} {
		got, err := assets.QueryDSL("domain="+marker+" AND "+c.clause, "service", 0, 50, 0)
		if err != nil {
			t.Fatalf("%s: %v", c.clause, err)
		}
		ids := []int64{}
		for _, a := range got {
			ids = append(ids, a.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, c.want) {
			t.Errorf("%s: got %v, want %v", c.clause, ids, c.want)
		}
	}
}
