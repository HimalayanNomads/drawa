import { Compartment, EditorState, Prec, Transaction } from '@codemirror/state';
import { EditorView, keymap } from '@codemirror/view';
import { yCollab, yUndoManagerKeymap } from 'y-codemirror.next';
import type { Copy } from './sharedsync';

// A shared window's editor (loaded with CodeMirror, on first edit): the text is the window's Yjs text, others'
// cursors show with their names, and Ctrl+Z undoes only your own changes (Yjs's undo manager, above CodeMirror's).

const lock = (on: boolean) => [EditorState.readOnly.of(!on), EditorView.editable.of(on)];

export function collab(copy: Copy, editable: boolean) {
  const slot = new Compartment();
  return {
    extensions: [
      Prec.highest(keymap.of(yUndoManagerKeymap)),
      // CodeMirror's own history would undo what others typed
      EditorState.transactionExtender.of(() => ({ annotations: Transaction.addToHistory.of(false) })),
      yCollab(copy.text, copy.awareness, { undoManager: copy.undo }),
      slot.of(lock(editable)),
    ],
    /** Turn editing off while the copy is out of date or view-only (selecting and copying still work). */
    setEditable(box: HTMLElement, on: boolean) {
      const dom = box.querySelector<HTMLElement>('.cm-editor');
      const view = dom ? EditorView.findFromDOM(dom) : null;
      view?.dispatch({ effects: slot.reconfigure(lock(on)) });
    },
  };
}
