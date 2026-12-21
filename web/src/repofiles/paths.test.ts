import { crumbs, dirOf, languageOf, pickReadme, resolveRef, sizeWords, slug } from './paths'

describe('repo paths', () => {
  it('resolves a reference against the file it is in', () => {
    expect(resolveRef('docs/a.md', 'b.md')).toBe('docs/b.md')
    expect(resolveRef('docs/a.md', './img/x.png')).toBe('docs/img/x.png')
    expect(resolveRef('docs/a.md', '../README.md#top')).toBe('README.md')
    expect(resolveRef('docs/a.md', '/LICENSE?plain=1')).toBe('LICENSE')
    expect(resolveRef('docs/a.md', 'sub/')).toBe('docs/sub/')
    expect(resolveRef('docs/a.md', 'my%20file.md')).toBe('docs/my file.md')
    expect(resolveRef('a.md', '..')).toBeNull()
    expect(resolveRef('docs/a.md', '../../x')).toBeNull()
    expect(resolveRef('a.md', 'https://x.example')).toBeNull()
    expect(resolveRef('a.md', '//x.example/y')).toBeNull()
    expect(resolveRef('a.md', 'a\\b')).toBeNull()
    expect(resolveRef('a.md', '%E0%A4%A')).toBeNull()
  })

  it('names directories, crumbs, readmes, languages and sizes', () => {
    expect(dirOf('a/b/c.md')).toBe('a/b')
    expect(dirOf('c.md')).toBe('')
    expect(crumbs('a/b/c.md')).toEqual([{ name: 'a', path: 'a' }, { name: 'b', path: 'a/b' }, { name: 'c.md', path: 'a/b/c.md' }])
    expect(pickReadme([{ name: 'readme', kind: 'file' }, { name: 'README.md', kind: 'file' }])?.name).toBe('README.md')
    expect(pickReadme([{ name: 'README.md', kind: 'dir' }])).toBeUndefined()
    expect(languageOf('cmd/main.go')).toBe('go')
    expect(languageOf('Dockerfile')).toBe('dockerfile')
    expect(languageOf('Makefile')).toBe('makefile')
    expect(languageOf('notes.txt')).toBe('')
    expect(sizeWords(10)).toBe('10 B')
    expect(sizeWords(2048)).toBe('2.0 KiB')
    expect(slug('Hello, World! 2')).toBe('hello-world-2')
  })
})
