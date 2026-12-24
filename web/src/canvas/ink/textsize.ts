// How big text on the drawing is, measured in its own font (the browser's, no layout read), and wrapping it to a width.
let context: CanvasRenderingContext2D | null = null;
export const LINE_HEIGHT = 1.25; // of the font size, as stroke.ts sets its lines

/** The handwriting font, loaded: text in it measures wrong before. Never fails: a fallback font is still readable. */
export const handFont = () =>
  Promise.race([
    document.fonts.load('500 18px "Virgil"').catch(() => []),
    new Promise(resolve => setTimeout(resolve, 2000)),
  ]);

/** The widest line of `text` at this font size, handwritten or in the interface font. */
export function textWidth(text: string, fontSize: number, hand = false): number {
  context ??= document.createElement('canvas').getContext('2d')!;
  const font = `500 100px ${getComputedStyle(document.documentElement).getPropertyValue(hand ? '--hand' : '--sans')}`; // your font can change
  if (context.font !== font) context.font = font;
  return (Math.max(...text.split('\n').map(line => context!.measureText(line).width)) * fontSize) / 100;
}
/** How tall `text` is at this font size. */
export const textHeight = (text: string, fontSize: number) => text.split('\n').length * LINE_HEIGHT * fontSize;

/** `text` with line breaks added so no line is wider than `width`. Its own breaks stay; a word that is too long gets
 *  a line to itself. */
export const wrapText = (text: string, fontSize: number, width: number, hand = false) =>
  text
    .split('\n')
    .flatMap(paragraph => {
      const lines: string[] = [];
      let line = '';
      for (const word of paragraph.split(' ')) {
        const longer = line ? `${line} ${word}` : word;
        if (line && textWidth(longer, fontSize, hand) > width) {
          lines.push(line);
          line = word;
        } else line = longer;
      }
      return [...lines, line];
    })
    .join('\n');
