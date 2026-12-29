// Paths on Windows and Unix. Run: cd web && pnpm dlx tsx src/lib/paths.check.ts
import { isAbs, relTo } from './paths';

const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};
eq(relTo('/home/me/app', '/home/me/app/src/a.ts'), 'src/a.ts', 'unix');
eq(relTo('/home/me/app', '/home/me/app2/a.ts'), '/home/me/app2/a.ts', 'a sibling');
eq(relTo('/home/me/app', '/home/me/app/a\\b'), 'a\\b', 'a backslash in a unix name');
eq(relTo('C:/Users/me/app', 'C:\\Users\\me\\app\\src\\a.ts'), 'src/a.ts', 'windows');
eq(relTo('C:/Users/me/app', 'c:/users/Me/app/src/A.ts'), 'src/A.ts', 'any case, the name as written');
eq(relTo('C:/Users/me/app', 'C:\\Users\\me\\other\\a.ts'), 'C:\\Users\\me\\other\\a.ts', 'outside');
eq(relTo('C:/Users/me/app', 'npm test'), 'npm test', 'not a path');
eq([isAbs('/a'), isAbs('C:/a'), isAbs('a/b'), isAbs('')].join(), 'true,true,false,false', 'isAbs');
