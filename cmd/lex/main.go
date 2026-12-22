// Command lex imports instruction files into a fragment codex and builds them.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"unicode"

	"github.com/aiseeq/lex/internal/lex"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		writeError(os.Stderr, err)
		os.Exit(exitCode(err))
	}
}

func writeError(w io.Writer, err error) {
	var target usageError
	if errors.As(err, &target) && target.help {
		fmt.Fprint(w, target.message)
		return
	}
	fmt.Fprintln(w, err)
}

type usageError struct {
	message string
	help    bool
}

func (e usageError) Error() string { return e.message }

func usage(message string) error { return usageError{message: message} }

type commandHelp struct {
	name, flags, description string
}

var commandHelpTable = []commandHelp{
	{"import", "--codex DIR [--refresh] FILE", "импортировать файл во фрагменты и манифест."},
	{"build", "--codex DIR [--check] [--force] [--no-header] [FILE]", "собрать файлы из манифестов."},
	{"absorb", "--codex DIR [--shared] [--force] FILE", "перенести правку собранного файла во фрагменты."},
	{"sub", "--codex DIR [-n N] OLD NEW FILE | --codex DIR -F SPEC FILE", "заменить точный текст в собранном файле правкой его фрагментов и пересобрать файл; вход как у sub: ровно N совпадений, всё или ничего."},
	{"check", "--codex DIR [--staged] [--outputs-under PATH] [--tree TREE] [--refs-only] [--decisions PATH] [--unmarked] [--roles]", "проверить кодекс и собранные файлы; предупреждать о ссылках по положению на строку, пункт, абзац или раздел и называть цель по смыслу; --roles печатает таблицу числа правил по ролям; см. lex guide."},
	{"status", "--codex DIR", "показать изменившиеся файлы и команды для них."},
	{"code-debt", "--codex DIR [--drop TARGET]", "показать или удалить запись о долге ссылок на код."},
	{"code-confirm", "--codex DIR FRAGMENT", "подтвердить ссылки фрагмента на код."},
	{"quotes-to-basis", "--codex DIR --report FILE [--apply] [--outputs-under PATH] [--tree TREE]", "перенести цитаты в поле основания."},
	{"override-confirm", "--codex DIR FRAGMENT", "подтвердить переопределения правил."},
	{"override-count", "--codex DIR", "посчитать переопределения правил."},
}

func commandHelpLine(command commandHelp) string {
	return fmt.Sprintf("  %s %s — %s\n", command.name, command.flags, command.description)
}

func commandUsageText(command commandHelp) string {
	return fmt.Sprintf("usage: lex %s %s\n%s\n", command.name, command.flags, command.description)
}

func helpText() string {
	var b strings.Builder
	b.WriteString("lex собирает кодекс инструкций из фрагментов по манифестам.\n\nКоманды:\n")
	for _, command := range commandHelpTable {
		b.WriteString(commandHelpLine(command))
	}
	b.WriteString("  --version — напечатать коммит сборки.\n\nподробно: lex guide\n")
	return b.String()
}

const guideText = `## Кодекс
Кодекс состоит из фрагментов frag/<файл>/<пункт>.md и манифестов manifest/*.yaml. Имена, начинающиеся с точки, видны через ls -A. Собранные файлы отмечены строкой <!-- lex: собран из … -->.
В манифесте отдельного файла укажи purpose: false, чтобы не печатать для него строки «Зачем».

## Статус
lex status --codex <кодекс> показывает файл, который отличается от последней сборки или записанного источника. Если манифест содержит built_sha256, status сверяет с ним файл и текущую сборку; без built_sha256 сверяет файл с source_sha256, убирая шапку lex при header: true. Правку только во фрагментах status не показывает: её находит lex check. Если собранного файла нет или у изменённого файла не читается фрагмент, status называет причину и продолжает список. Если изменился только файл, при header: true подходит lex absorb. При header: false status предлагает lex import --refresh, если refresh перенесёт правку во фрагменты и пройдёт проверки; иначе — lex absorb. При прежнем числе фрагментов refresh отказывает до записи, если потерял бы непустую шапку без пары (кроме одних ссылок на код и их хешей), и в этом случае status сообщает причину без команды. Правь текст отдельно от вставки или удаления пунктов, иначе refresh может потерять шапку с предупреждением. Если файл и фрагменты разошлись, status называет обе команды: lex absorb --force сохраняет текст файла и теряет правки текста фрагментов, которых нет в файле; lex build --force сохраняет фрагменты и теряет правки файла. Код выхода: 0 — список пуст, 1 — в списке есть файлы или status не смог прочесть кодекс (тогда ошибка в stderr), 2 — ошибка вызова.

## Правка собранного файла
Правь собранный файл командой lex sub --codex <кодекс> [-n N] OLD NEW <файл> или lex sub --codex <кодекс> -F SPEC <файл>: вход как у sub — точный текст, ровно N совпадений во всём файле (по умолчанию 1), всё или ничего; OLD, начинающийся с «-», пиши после --. lex sub находит каждое совпадение в файле, вносит правку в тот фрагмент, из которого собрана эта строка, и пересобирает файл. Правка в строке «Зачем: …» меняет поле цель фрагмента; совпадение на границе двух пунктов правит оба. После сборки файл обязан совпасть байт в байт с файлом, к которому та же замена применена напрямую; иначе lex sub ничего не меняет, выходит с кодом 1 и печатает в stderr причину и запасной путь. lex sub правит формулировки, а не состав пунктов: новый пункт, абзац или заголовок, удалённый пункт и текст, переехавший из одного пункта в другой, он не вносит — у каждого пункта свои поля, а lex sub их не создаёт и не переносит; для таких правок — запасной путь. Строку шапки lex и метку «Зачем:» lex sub не правит. Если правленый фрагмент общий, lex sub пересобирает и другие файлы из него и называет их в stdout; если в одном из них есть правка, которой нет во фрагментах, lex sub отказывает. Как build и absorb, lex sub печатает изменённые файлы кодекса и git add для репозитория конфигурации.

Запасной путь — когда lex sub отказал или правку не выразить заменой текста: правь собранный файл прямо в нём, затем выполни команду из его шапки: lex absorb --codex <кодекс> <файл>. При правке того же фрагмента absorb снимает draft: true и сохраняет остальные поля шапки. При угрозе потери шапки absorb отказывает до записи. С --force эти поля могут пропасть. Если absorb отказывает из-за правок фрагментов после сборки, запусти lex absorb --force --codex <кодекс> <файл>, чтобы сохранить файл, либо lex build --force --codex <кодекс> <файл>, чтобы сохранить фрагменты. Подсказка для общего фрагмента уже содержит --shared и называет другие файлы из него: их правки в нём, которых нет в этом файле, пропадут. Правку, пересекающую границу двух пунктов, и правку, после переноса которой сборка не дала бы тот же файл, absorb не переносит: сохраняет файл черновиком в <кодекс>/drafts и не меняет фрагменты; перенеси её оттуда вручную.

После правки любым путём запусти lex check --codex <кодекс>; успешная проверка возвращает код 0.

## Сбой записи при refresh
lex import --refresh проверяет права до первой записи, но сбой посреди записи (нет места, предел размера файла, жёсткая ссылка внутри frag) оставляет кодекс записанным частично. Повтор команды этого не чинит: ссылки переопределяет остаются на прежних номерах. Чини снимком, снятым до refresh:
1. До refresh: cp -a <кодекс> <кодекс>.before
2. При ошибке устрани её причину и верни снимок: mv <кодекс> <кодекс>.failed && cp -a <кодекс>.before <кодекс>
3. Повтори lex import --codex <кодекс> --refresh <файл>, затем lex build и lex check.
Снимка нет — верни из git frag, manifest и code-link-debt.json; незакоммиченные правки кодекса при этом теряются, поэтому сначала сохрани копию кодекса. Если кодекс после снимка меняла другая сессия, перенеси её правки из <кодекс>.failed.

## Поля шапки фрагмента
цель — зачем нужно правило; основание — источник или причина; снять_когда заполняют по надобности, только если известно, что сделает правило ненужным. У заголовков, шапок скиллов и пунктов с непустым вид цель и снять_когда пусты, а основание может хранить след правки: кто переписал пункт и по чьему слову. Поле вид помечает шаг, указатель или справку. lex check такие фрагменты правилами не считает; тип: правило вместе с непустым вид — предупреждение. Найди фрагмент пункта: grep -rl '<слова пункта>' <кодекс>/frag. После правки пересобери файл: lex build --codex <кодекс> <файл>. lex check предупреждает о правиле (поле тип: правило или непустое любое из полей цель, основание, снять_когда), у которого пусто цель или основание, о цитате пользователя в тексте фрагмента, о пересказе пункта в цели и о ссылках по положению на строку, пункт, абзац или раздел («выше», «ниже», предыдущий или следующий). Названные в кавычках или коде пункты и разделы не считаются ссылками по положению. Для каждого предложения пункта оценивается доля значимых основ цели, найденных в нём; берётся максимум. Порог — 0.5, совпасть должны как минимум две основы. Длина основы — первые 5 букв слова после снятия типичных русских окончаний (короткие слова не обрезаются). Это список кандидатов на просмотр, а не точный вердикт. Считает пункты без полей. Постоянное правило при заполненном снять_когда пишут как «не снимается — <почему одной фразой>»; lex check предупреждает о голом «не снимается», об общей причине без пояснения («суждение», «страховка», «кодом», «принцип»; и внутри значения: «<часть> не снимается: это страховка.») и о «не снимается, пока X» или «пока X — не снимается» — это условие снятия, его пишут голым условием X. Предупреждает и о фрагменте с шапкой и пустым текстом; если у такого фрагмента нет полей, а текст — одни пустые строки, это разделитель: перенеси пустую строку в соседний фрагмент, потом убери этот. В конец сводки добавляются «правил без цели: N; пунктов без полей: M; цель пересказывает пункт: K; ссылок по положению: L; постоянных правил: P, из них без причины: B, с общей причиной: G; «не снимается, пока»: U; пустых фрагментов: E; пустых разделителей: S». С --unmarked печатает пути таких пунктов; с --refs-only правила не проверяются и этой строки нет. Код выхода от этих предупреждений не меняется.

Файл roles.tsv задаёт роли, пределы и сборки табуляцией в колонках «роль», «предел», «манифесты»; имена манифестов указываются без .yaml через пробел. Токены {project} и {project-rules} раскрываются в манифесты проекта и его .claude/rules. lex check предупреждает о сборке сверх предела; --roles печатает предупреждения бюджета и таблицу всех сборок для ручной сверки. Без roles.tsv проверка бюджета не выполняется.

## Не твой файл
Когда lex build --force <файл> затирает, а lex absorb <файл> переносит во фрагменты правку, которой во фрагментах нет, они печатают строку warning со временем правки и состоянием файла и фрагментов в git. Если правку делал не ты, другая сессия могла ещё работать с файлом — дождись её завершения, прежде чем коммитить. Если lex build или lex check называет файл с незавершённой правкой, не трогай файл и не ставь --force.

## Коммит
Собранные файлы в репозитории проекта lex build называет строкой project repository …: их коммитит тот, кто ведёт этот репозиторий, — поставь ему задачу; у репозитория нет ведущего — закоммить их в нём сам.

lex absorb и lex build печатают изменённые файлы; если кодекс лежит внутри ~/.claude и найден ~/.claude-config.git, они также печатают git add для этого репозитория. Закоммить эти изменения в репозитории конфигурации Claude. Кодекс, лежащий в репозитории проекта, коммить в этом репозитории вместе с изменёнными собранными файлами.
`

func findCommand(name string) (commandHelp, bool) {
	for _, command := range commandHelpTable {
		if command.name == name {
			return command, true
		}
	}
	return commandHelp{}, false
}

func exitCode(err error) int {
	var target usageError
	if errors.As(err, &target) {
		return 2
	}
	return 1
}

func flagValue(args []string, index *int, flag, description string) (string, error) {
	*index++
	if *index >= len(args) || args[*index] == "" || strings.HasPrefix(args[*index], "-") {
		return "", usage(fmt.Sprintf("%s requires %s", flag, description))
	}
	return args[*index], nil
}

type cliOptions struct {
	command, codex, source, outputsUnder, tree, decisions, report, drop        string
	refresh, check, force, shared, staged, noHeader, refsOnly, unmarked, roles bool
	applyQuotes                                                                bool
	rawArgs                                                                    []string // sub: its arguments, read by parseSubArguments
}

func run(args []string) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(helpText())
		return nil
	}
	if len(args) == 1 && args[0] == "guide" {
		fmt.Print(guideText)
		return nil
	}
	if len(args) == 1 && args[0] == "--version" {
		version, err := buildVersion(readBuildInfo())
		if err != nil {
			return err
		}
		fmt.Println(version)
		return nil
	}
	if len(args) == 0 {
		return usageError{message: helpText(), help: true}
	}
	command, known := findCommand(args[0])
	if !known {
		return usageError{message: helpText(), help: true}
	}
	if command.name == "sub" {
		// sub reads its own arguments: OLD and NEW may look like flags of the shared parser.
		return dispatch(cliOptions{command: "sub", rawArgs: args[1:]})
	}
	for _, arg := range args[1:] {
		if arg == "-h" || arg == "--help" {
			fmt.Print(commandUsageText(command))
			return nil
		}
	}
	opts, err := parseArguments(args)
	if err != nil {
		return err
	}
	return dispatch(opts)
}

var readBuildInfo = debug.ReadBuildInfo

// buildVersion names the commit of the build. graft keys its gate passes by this line, so a build that no commit
// describes has no version: two such builds would look the same.
func buildVersion(info *debug.BuildInfo, ok bool) (string, error) {
	if !ok {
		return "", errors.New("lex --version: no build information")
	}
	var revision, modified string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	if revision == "" || modified != "false" {
		return "", fmt.Errorf("lex --version: not built from a clean commit (vcs.revision=%q, vcs.modified=%q)", revision, modified)
	}
	return "lex " + revision, nil
}

func parseArguments(args []string) (cliOptions, error) {
	if len(args) == 0 {
		return cliOptions{}, usage("usage: lex import|build --codex DIR")
	}
	opts := cliOptions{command: args[0]}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--codex":
			value, err := flagValue(args, &i, "--codex", "a directory")
			if err != nil {
				return opts, err
			}
			opts.codex = value
		case "--drop":
			if err := parseDrop(&opts, args, &i); err != nil {
				return opts, err
			}
		case "--refresh":
			opts.refresh = true
		case "--apply":
			opts.applyQuotes = true
		case "--check":
			opts.check = true
		case "--force":
			opts.force = true
		case "--shared":
			opts.shared = true
		case "--staged":
			opts.staged = true
		case "--decisions", "--outputs-under", "--tree", "--report":
			value, err := flagValue(args, &i, arg, "a path")
			if err != nil {
				return opts, err
			}
			setCheckPath(&opts, arg, value)
		case "--no-header":
			opts.noHeader = true
		default:
			if parseBooleanFlag(&opts, arg) {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return opts, usage(fmt.Sprintf("unknown flag %s", arg))
			}
			if opts.source != "" {
				return opts, usage("import accepts one file")
			}
			opts.source = arg
		}
	}
	if err := validateParsedOptions(opts); err != nil {
		return opts, err
	}
	return opts, nil
}

func validateParsedOptions(opts cliOptions) error {
	if opts.codex == "" {
		return usage("--codex DIR is required")
	}
	if opts.roles && opts.command != "check" {
		return usage("--roles is only accepted by lex check")
	}
	return nil
}

func parseBooleanFlag(opts *cliOptions, arg string) bool {
	switch arg {
	case "--refs-only":
		opts.refsOnly = true
	case "--unmarked":
		opts.unmarked = true
	case "--roles":
		opts.roles = true
	default:
		return false
	}
	return true
}

func parseDrop(opts *cliOptions, args []string, index *int) error {
	value, err := flagValue(args, index, "--drop", "a target")
	if err != nil {
		return err
	}
	if opts.command != "code-debt" || opts.drop != "" {
		return usage("--drop is only accepted once by code-debt")
	}
	opts.drop = value
	return nil
}

func setCheckPath(opts *cliOptions, flag, value string) {
	switch flag {
	case "--decisions":
		opts.decisions = value
	case "--outputs-under":
		opts.outputsUnder = value
	case "--tree":
		opts.tree = value
	case "--report":
		opts.report = value
	}
}
func dispatch(opts cliOptions) error {
	switch opts.command {
	case "import":
		return importCommand(opts)
	case "build":
		return buildCommand(opts)
	case "absorb":
		return absorbCommand(opts)
	case "sub":
		return subCommand(opts.rawArgs)
	case "check":
		return checkCommand(opts)
	case "status":
		return statusCommand(opts)
	case "code-debt":
		if opts.source != "" {
			return usage("usage: lex code-debt --codex DIR [--drop TARGET]")
		}
		if opts.drop != "" {
			return lex.DropCodeDebt(opts.codex, opts.drop)
		}
		entries, err := lex.CodeDebt(opts.codex)
		for _, entry := range entries {
			fmt.Println(entry)
		}
		return err
	case "code-confirm":
		if opts.source == "" {
			return usage("usage: lex code-confirm --codex DIR FRAGMENT")
		}
		return lex.ConfirmCodeLinks(opts.codex, opts.source)
	case "quotes-to-basis":
		return quotesToBasisCommand(opts)
	case "override-confirm":
		if opts.source == "" {
			return usage("usage: lex override-confirm --codex DIR FRAGMENT")
		}
		return lex.ConfirmOverrides(opts.codex, opts.source)
	case "override-count":
		if opts.source != "" {
			return usage("usage: lex override-count --codex DIR")
		}
		entries, err := lex.CountOverrides(opts.codex)
		for _, entry := range entries {
			fmt.Println(entry)
		}
		return err
	default:
		return usage(fmt.Sprintf("unknown command %q", opts.command))
	}
}

func quotesToBasisCommand(o cliOptions) error {
	if o.source != "" || o.check || o.refresh || o.force || o.shared || o.staged || o.noHeader || o.refsOnly || o.unmarked || o.decisions != "" || o.report == "" || o.tree != "" && o.outputsUnder == "" {
		return usage("usage: lex quotes-to-basis --codex DIR --report FILE [--apply] [--outputs-under PATH [--tree TREE]]")
	}
	return lex.QuotesToBasis(o.codex, lex.QuotesToBasisOptions{Apply: o.applyQuotes, Report: o.report, OutputsUnder: o.outputsUnder, Tree: o.tree})
}
func importCommand(o cliOptions) error {
	if o.source == "" || o.check {
		return usage("usage: lex import --codex DIR [--refresh] FILE")
	}
	return lex.Import(o.codex, o.source, o.refresh)
}
func buildCommand(o cliOptions) error {
	if o.force && o.source == "" {
		return usage("назови файл: lex build --force <файл>")
	}
	if o.refresh {
		return usage("usage: lex build --codex DIR [--check] [--no-header] [FILE]; --force requires FILE and permits overwriting manual edits during a build")
	}
	if o.noHeader && !o.check {
		return usage("usage: lex build --codex DIR --check --no-header [FILE]; --force requires FILE and permits overwriting manual edits during a build")
	}
	if o.noHeader {
		return lex.BuildCheckOptions(o.codex, lex.BuildCheckOptionsValue{NoHeader: true, Output: o.source})
	}
	var outputs []string
	paths, err := lex.BuildWithOptionsAndPaths(o.codex, lex.BuildOptions{Check: o.check, Force: o.force, Output: o.source, WrittenOutputs: &outputs})
	if len(paths) > 0 {
		printCodexChangeHint(o.codex, paths)
	}
	if !o.check {
		printProjectRepositoryChanges(outputs)
	}
	return err
}

func printProjectRepositoryChanges(outputs []string) {
	byRepo := make(map[string][]string)
	rootByDir := make(map[string]string)
	for _, output := range outputs {
		dir := filepath.Dir(output)
		root, found := rootByDir[dir]
		if !found {
			cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
			cmd.Env = lex.GitStatusEnv()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			data, err := cmd.Output()
			if err != nil {
				rootByDir[dir] = ""
				if !strings.Contains(stderr.String(), "not a git repository") {
					fmt.Fprintf(os.Stderr, "warning: cannot find git repository for output %s: %v\n", output, err)
				}
				continue
			}
			root = strings.TrimSpace(string(data))
			rootByDir[dir] = root
		}
		if root == "" {
			continue
		}
		byRepo[root] = append(byRepo[root], output)
	}
	roots := slices.Sorted(maps.Keys(byRepo))
	for _, root := range roots {
		outputs := byRepo[root]
		relatives := make([]string, 0, len(outputs))
		seen := make(map[string]bool)
		for _, output := range outputs {
			rel, err := filepath.Rel(root, output)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: cannot make output path relative to %s: %v\n", root, err)
				continue
			}
			if !seen[rel] {
				seen[rel] = true
				relatives = append(relatives, rel)
			}
		}
		slices.Sort(relatives)
		if len(relatives) == 0 {
			continue
		}
		words := make([]string, len(relatives))
		for i, path := range relatives {
			words[i] = shellWord(path)
		}
		args := append([]string{"--literal-pathspecs", "-C", root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--"}, relatives...)
		cmd := exec.Command("git", args...)
		cmd.Env = lex.GitStatusEnv()
		data, err := cmd.Output()
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: cannot read git status in %s: %v\n", root, err)
			continue
		}
		changed := make(map[string]bool)
		for record := range bytes.SplitSeq(data, []byte{0}) {
			if len(record) < 4 {
				continue
			}
			changed[string(record[3:])] = true
		}
		var wordsChanged []string
		for i, path := range relatives {
			if changed[path] {
				wordsChanged = append(wordsChanged, words[i])
			}
		}
		if len(wordsChanged) > 0 {
			fmt.Printf("project repository %s: not committed: %s\n", root, strings.Join(wordsChanged, " "))
		}
	}
}

func absorbCommand(o cliOptions) error {
	if o.source == "" || o.check {
		return usage("usage: lex absorb --codex DIR [--shared] [--force] FILE")
	}
	paths, err := lex.AbsorbWithPaths(o.codex, o.source, lex.AbsorbOptions{Shared: o.shared, Force: o.force, DraftDir: o.codex})
	if len(paths) > 0 {
		printCodexChangeHint(o.codex, paths)
	}
	return err
}

func printCodexChangeHint(codex string, paths []string) {
	for _, path := range paths {
		fmt.Println(path)
	}
	command, err := configAddCommand(codex, paths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: no git add hint for the config repository: %v\n", err)
		return
	}
	if command != "" {
		fmt.Println(command)
	}
}

// configAddCommand returns the git add line for paths when the codex sits under ~/.claude
// and ~/.claude-config.git exists; it is empty for any other codex, including when the home
// folder is unknown, since no codex can then be placed under it.
func configAddCommand(codex string, paths []string) (string, error) {
	home := os.Getenv("HOME") // as os.UserHomeDir on Unix
	if home == "" {
		return "", nil // no home folder: no codex is under ~/.claude, so there is no hint to give
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("resolve home: %w", err)
	}
	if codex, err = filepath.Abs(codex); err != nil {
		return "", fmt.Errorf("resolve codex: %w", err)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(codex); resolveErr == nil {
		codex = resolved
	}
	if resolved, resolveErr := filepath.EvalSymlinks(home); resolveErr == nil {
		home = resolved
	}
	rel, err := filepath.Rel(filepath.Join(home, ".claude"), codex)
	if err != nil {
		return "", fmt.Errorf("place codex under home: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", nil
	}
	configRepo := filepath.Join(home, ".claude-config.git")
	info, err := os.Stat(configRepo)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("config repository: %w", err)
	}
	if !info.IsDir() {
		return "", nil
	}
	words := make([]string, len(paths))
	for i, path := range paths {
		words[i] = shellWord(path)
	}
	return fmt.Sprintf("git --git-dir=%s --work-tree=%s add -- %s", shellWord(configRepo), shellWord(home), strings.Join(words, " ")), nil
}

// shellWord prints a path bare when the shell reads it back unchanged, quoted otherwise.
func shellWord(path string) string {
	for _, r := range path {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_./%+,:=@-", r) {
			return lex.ShellQuoteArg(path)
		}
	}
	if path == "" {
		return "''"
	}
	return path
}

func checkCommand(o cliOptions) error {
	if err := validateCheckOptions(o); err != nil {
		return err
	}
	if o.roles {
		return roleReportCommand(o.codex)
	}
	warnings, err := lex.CheckWithWarnings(o.codex, lex.CheckOptions{Staged: o.staged, OutputsUnder: o.outputsUnder, Tree: o.tree, RefsOnly: o.refsOnly, Decisions: o.decisions})
	seenUnmarked := make(map[string]bool)
	for _, warning := range warnings {
		if lex.IsPermanentRuleNote(warning) || lex.IsRoleBudgetNote(warning) {
			continue
		}
		isUnmarked := strings.HasSuffix(warning, ": item has no fields")
		if isUnmarked && !o.unmarked {
			continue
		}
		if isUnmarked && seenUnmarked[warning] {
			continue
		}
		if isUnmarked {
			seenUnmarked[warning] = true
		}
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	if !o.refsOnly {
		fmt.Fprintln(os.Stderr, lex.RuleWarningSummary(warnings))
	}
	return err
}

func validateCheckOptions(o cliOptions) error {
	if o.source != "" || o.check || o.refresh {
		return usage("usage: lex check --codex DIR [--staged] [--outputs-under PATH] [--tree TREE]")
	}

	if o.tree != "" && o.outputsUnder == "" {
		return usage("--tree requires --outputs-under")
	}
	if o.staged && o.outputsUnder != "" {
		return usage("--staged cannot be combined with --outputs-under")
	}
	if o.roles && (o.staged || o.outputsUnder != "" || o.refsOnly || o.unmarked || o.decisions != "") {
		return usage("--roles cannot be combined with --staged, --outputs-under, --refs-only, --unmarked, or --decisions")
	}
	return nil
}

func roleReportCommand(codex string) error {
	builds, err := lex.RoleBuilds(codex)
	if err != nil || len(builds) == 0 {
		return err
	}
	for _, build := range builds {
		if build.Rules > build.Limit {
			fmt.Fprintln(os.Stderr, "warning:", lex.RoleBudgetWarning(build))
		}
	}
	fmt.Fprintln(os.Stderr, lex.RoleBudgetSummary(builds))
	fmt.Println("роль\tпроект\tправил\tпредел")
	for _, build := range builds {
		fmt.Printf("%s\t%s\t%d\t%d\n", build.Role, build.Project, build.Rules, build.Limit)
	}
	return nil
}
func statusCommand(o cliOptions) error {
	if o.source != "" || o.check || o.refresh {
		return usage("usage: lex status --codex DIR")
	}
	entries, err := lex.Status(o.codex)
	if err != nil {
		return err
	}
	for i := range entries {
		fmt.Println(statusLine(&entries[i]))
	}
	if len(entries) > 0 {
		return errors.New("files differ from the codex")
	}
	return nil
}

func statusLine(entry *lex.StatusEntry) string {
	if entry.Message != "" {
		return entry.Message
	}
	prefix := entry.Manifest + ": " + entry.Output + "; "
	switch {
	case entry.Problem != "":
		if entry.ProblemFile {
			return prefix + "cannot read the file: " + entry.Problem
		}
		return prefix + "cannot build from the fragments: " + entry.Problem
	case entry.Refusal != "":
		return prefix + entry.Refusal
	case entry.ForeignCodex != "":
		return prefix + "the file carries " + lex.ForeignHeaderPhrase(entry.ForeignCodex) +
			", so lex import and lex absorb refuse it; if this codex owns the file, run " + entry.Command +
			" to rebuild it from the fragments (edits in the file are lost)"
	case entry.KeepFragments != "":
		summary := entry.ConflictSummary
		if summary == "" {
			summary = "the file and its fragments both changed since the last build"
		}
		return prefix + summary + "; run " + entry.Command +
			" to keep the file's text and drop the fragment text edits that are not in the file, or " + entry.KeepFragments +
			" to keep the fragments and drop the file's edits" + entry.SharedHint
	default:
		return prefix + "run " + entry.Command + entry.SharedHint
	}
}
