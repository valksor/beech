package transfer

import (
	"slices"
	"testing"
)

func TestArgumentsKeepNoSecretAndAllElse(t *testing.T) {
	for _, test := range []struct{ args, want []string }{
		{[]string{"--header=Authorization: Bearer planted"}, []string{"--header=Authorization: Bearer ${AUTHORIZATION}"}},
		{[]string{"--header=X-Api-Key: planted"}, []string{"--header=X-Api-Key: ${X_API_KEY}"}},
		{[]string{"--env=API_KEY=planted"}, []string{"--env=API_KEY=${API_KEY}"}},
		{[]string{"Server=db;Password=planted;Timeout=5"}, []string{"Server=db;Password=${PASSWORD};Timeout=5"}},
		{[]string{"--db=Server=db; Pwd=planted"}, []string{"--db=Server=db; Pwd=${PWD}"}},
		{[]string{"jdbc:sqlserver://db;password=planted"}, []string{"jdbc:sqlserver://db;password=${PASSWORD}"}},
		{[]string{"-u", "me:planted"}, []string{"-u", "me:${USER_PASSWORD}"}},
		{[]string{"--user", "me:planted"}, []string{"--user", "me:${USER_PASSWORD}"}},
		{[]string{"--user=me:planted"}, []string{"--user=me:${USER_PASSWORD}"}},

		{[]string{"http://me:planted@db.example.invalid/;password=planted"}, []string{"${URL}"}},

		// The same forms without a secret stay.
		{[]string{"--header=Accept: text/plain"}, nil},
		{[]string{"--env=REGION=north"}, nil},
		{[]string{"Server=db;Database=beds"}, nil},
		{[]string{"--db=Server=db;Timeout=5"}, nil},
		{[]string{"--env=API_KEY=${API_KEY}"}, nil},
		{[]string{"Server=db;Password=${DB_PASSWORD}"}, nil},
		{[]string{"-u", "me"}, nil},
		{[]string{"-u", "1000:1000"}, nil},
		{[]string{"--user", "me:${PASSWORD}"}, nil},
		{[]string{"--user=me"}, nil},
		{[]string{"-u", "script.py"}, nil},
		{[]string{"--url=http://db.example.invalid/beds"}, nil},
		{[]string{"--mode=a;b"}, nil},
	} {
		got := slices.Clone(test.args)
		(&secretsOf{}).args(got, "args")
		want := test.want
		if want == nil {
			want = test.args
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", test.args, got, want)
		}
	}
}
