# Skill registry

`registry.json` is a deterministic index of every `skills/<name>/SKILL.md` in
this repository. It exists so the workbench, documentation and release tooling
can discover skills without loading or executing them.

Generate or verify it from the repository root:

```powershell
go run ./tools/skillregistry -root skills -out skills/registry.json
go run ./tools/skillregistry -root skills -out skills/registry.json -check
```

The generator reads only the YAML frontmatter fields `name` and `description`.
It never imports a skill, resolves its requirements or runs its commands. When a
skill lacks frontmatter metadata, the registry keeps the directory name, derives
a fallback description from the first paragraph and marks
`metadata_complete: false` with a `metadata_issue`. The current index has 54
skills; `canvas` is the only entry with incomplete metadata because its
`SKILL.md` starts with a heading instead of frontmatter.

Do not hand-edit `registry.json`. Change `SKILL.md` metadata and regenerate. A
duplicate `name` is a hard error so two directories cannot silently claim the
same skill identity.
