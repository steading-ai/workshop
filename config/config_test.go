package config_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/pflag"

	"github.com/steading-ai/workshop/config"
)

type settings struct {
	Listen  string        `config:"listen"`
	Debug   bool          `config:"debug"`
	Timeout time.Duration `config:"timeout"`
	Workers int           `config:"workers"`
	Queues  []string      `config:"queues"`
	Token   string        `config:"token"`
}

var table = config.Table{Prefix: "THRESH", Keys: []config.Key{
	{Name: "listen", Flag: "listen", Default: ":9090", Usage: "the address to serve on"},
	{Name: "debug", Flag: "debug", Default: "false", Usage: "log at debug level"},
	{Name: "timeout", Default: "30s", Usage: "how long a request may take", Former: []string{"request_timeout"}},
	{Name: "workers", Flag: "workers", Default: "4", Usage: "how many requests run at once | at most"},
	{Name: "queues", Default: "default", Usage: "the queues to serve"},
	{Name: "token", Env: "THRESH_API_TOKEN", Flag: "token", Usage: "the API token", Secret: true},
}}

func environment(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func flagSet(args ...string) *pflag.FlagSet {
	GinkgoHelper()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	config.Bind(table, flags)
	Expect(flags.Parse(args)).To(Succeed())
	return flags
}

var _ = Describe("Load", Label("unit"), func() {
	It("takes the flag over the environment over the default, and an empty variable as unset", func() {
		env := environment(map[string]string{"THRESH_LISTEN": ":1", "THRESH_DEBUG": "", "THRESH_WORKERS": "8"})
		s, sources, err := config.Load[settings](table, flagSet("--listen", ":2"), env)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Listen).To(Equal(":2"))
		Expect(s.Workers).To(Equal(8))
		Expect(s.Debug).To(BeFalse())
		Expect(s.Timeout).To(Equal(30 * time.Second))
		Expect(s.Queues).To(Equal([]string{"default"}))
		Expect(sources.Keys).To(ContainElements(
			config.Source{Key: "listen", Source: "flag", Value: ":2"},
			config.Source{Key: "debug", Source: "default", Value: "false"},
			config.Source{Key: "workers", Source: "env:THRESH_WORKERS", Value: "8"},
		))

		s, _, err = config.Load[settings](table, nil, environment(map[string]string{"THRESH_LISTEN": ""}))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Listen).To(Equal(":9090"))
	})

	It("never shows a secret in its sources, however they are printed", func() {
		const secret = "s3cr3t-value"
		s, sources, err := config.Load[settings](table, nil, environment(map[string]string{"THRESH_API_TOKEN": secret}))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Token).To(Equal(secret))
		Expect(sources.String()).NotTo(ContainSubstring(secret))
		Expect(fmt.Sprintf("%+v", sources)).NotTo(ContainSubstring(secret))
		Expect(fmt.Sprintf("%#v", sources)).NotTo(ContainSubstring(secret))
		Expect(sources.String()).To(ContainSubstring("token=REDACTED (env:THRESH_API_TOKEN)"))

		_, sources, err = config.Load[settings](table, flagSet("--token", secret), environment(nil))
		Expect(err).NotTo(HaveOccurred())
		Expect(sources.String()).NotTo(ContainSubstring(secret))
	})

	It("reads a former name, with one warning naming the key", func() {
		s, sources, err := config.Load[settings](table, nil, environment(map[string]string{"THRESH_REQUEST_TIMEOUT": "5s"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Timeout).To(Equal(5 * time.Second))
		Expect(sources.Warnings).To(Equal([]string{"THRESH_REQUEST_TIMEOUT is now THRESH_TIMEOUT (key timeout)"}))

		_, sources, err = config.Load[settings](table, nil, environment(map[string]string{"THRESH_REQUEST_TIMEOUT": "5s", "THRESH_TIMEOUT": "6s"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(sources.Warnings).To(BeEmpty())
	})

	It("reads a key's former flag, with a warning", func() {
		t := config.Table{Prefix: "X", Keys: []config.Key{{Name: "listen", Flag: "listen", Former: []string{"addr"}}}}
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		config.Bind(t, flags)
		Expect(flags.Parse([]string{"--addr", ":3"})).To(Succeed())
		s, sources, err := config.Load[struct {
			Listen string `config:"listen"`
		}](t, flags, environment(nil))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Listen).To(Equal(":3"))
		Expect(sources.Warnings).To(Equal([]string{"flag --addr is now --listen (key listen)"}))
	})

	It("parses booleans and durations strictly, naming the key and the source", func() {
		_, _, err := config.Load[settings](table, nil, environment(map[string]string{"THRESH_DEBUG": "yes"}))
		Expect(err).To(MatchError(`config: key debug from env:THRESH_DEBUG: "yes" isn't true or false`))
		_, _, err = config.Load[settings](table, nil, environment(map[string]string{"THRESH_TIMEOUT": "30"}))
		Expect(err).To(MatchError(`config: key timeout from env:THRESH_TIMEOUT: "30" has no unit, such as s or ms`))
		_, _, err = config.Load[settings](table, flagSet("--workers", "many"), environment(nil))
		Expect(err).To(MatchError(`config: key workers from flag: "many" isn't an integer`))
	})

	It("refuses a key without a field and a field without a key", func() {
		_, _, err := config.Load[struct {
			Listen string `config:"listen"`
			Other  string `config:"other"`
		}](config.Table{Prefix: "X", Keys: []config.Key{{Name: "listen"}, {Name: "missing"}}}, nil, environment(nil))
		Expect(err).To(MatchError(ContainSubstring(`key missing has no field tagged config:"missing"`)))
		Expect(err).To(MatchError(ContainSubstring(`field tagged config:"other" has no key`)))
		Expect(err).To(MatchError(config.ErrTable))
	})
})

var _ = Describe("Reference", Label("unit"), func() {
	It("renders the table as Markdown, the same bytes every time, without a secret's default", func() {
		t := table
		t.Keys = append(t.Keys, config.Key{Name: "seed", Default: "hunter2", Secret: true, Usage: "a seed"})
		first := config.Reference(t)
		Expect(config.Reference(t)).To(Equal(first))
		Expect(first).To(HavePrefix("| Key | Environment | Flag | Default | Usage |\n|---|---|---|---|---|\n| `listen` | `THRESH_LISTEN` | `--listen` | `:9090` | the address to serve on |\n"))
		Expect(first).To(ContainSubstring("| `timeout` | `THRESH_TIMEOUT` |  | `30s` | how long a request may take Formerly request_timeout. |\n"))
		Expect(first).To(ContainSubstring(`how many requests run at once \| at most`))
		Expect(first).To(ContainSubstring("| `seed` | `THRESH_SEED` |  | REDACTED | a seed |\n"))
		Expect(first).NotTo(ContainSubstring("hunter2"))
	})
})
