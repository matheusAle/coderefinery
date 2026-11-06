export function size(n: number, kind: string, a: boolean, b: boolean): string {
  const big = n > 10 ? "big" : "small";
  switch (kind) {
    case "x":
      return big;
    default:
      return a && b ? "both" : "one";
  }
}

export const twice = (n: number): number => n * 2;
