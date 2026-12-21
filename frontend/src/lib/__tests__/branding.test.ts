import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const sourceRoot = resolve(process.cwd(), 'src');
const forbidden = [
  '面试吧',
  'miashiba',
  '共享后端',
  '共享账号',
  '共享业务',
  '原前端',
  '同一账号',
];

const collectSourceFiles = (directory: string): string[] =>
  readdirSync(directory).flatMap((name) => {
    const fullPath = join(directory, name);
    if (statSync(fullPath).isDirectory()) {
      return name === '__tests__' ? [] : collectSourceFiles(fullPath);
    }
    return /\.(?:ts|tsx|css)$/.test(name) ? [fullPath] : [];
  });

describe('InterMind brand isolation', () => {
  it('does not expose inherited branding or shared-boundary language in frontend source', () => {
    const matches = collectSourceFiles(sourceRoot).flatMap((file) => {
      const content = readFileSync(file, 'utf8').toLowerCase();
      return forbidden
        .filter((term) => content.includes(term.toLowerCase()))
        .map((term) => `${file}: ${term}`);
    });

    expect(matches).toEqual([]);
  });
});

