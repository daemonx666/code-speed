"use strict";

// ask is the page's own confirm() and prompt(): the app's webview on macOS
// has neither (confirm answers false and prompt null without showing
// anything), so a button behind one would do nothing.
//
//   if (!(await ask(message, { ok: "Delete", danger: true }))) return;
//   const name = await ask(message, { input: "suggested" }); // null: cancelled
function ask(message, { ok = t("ask.ok"), danger = false, input = null } = {}) {
  return new Promise((resolve) => {
    const make = (tag, cls, text) => {
      const e = document.createElement(tag);
      if (cls) e.className = cls;
      if (text != null) e.textContent = text;
      return e;
    };
    const dialog = make("dialog", "ask");
    const form = make("form");
    form.method = "dialog";
    const text = make("p", "ask-text", message);
    text.id = "ask-text";
    dialog.setAttribute("role", "alertdialog");
    dialog.setAttribute("aria-labelledby", text.id);
    form.append(text);
    let field = null;
    if (input != null) {
      field = make("input");
      field.type = "text";
      field.value = input;
      field.setAttribute("aria-labelledby", text.id);
      form.append(field);
    }
    const row = make("div", "ask-buttons");
    const no = make("button", "btn", t("ask.cancel"));
    no.type = "button";
    const yes = make("button", "btn " + (danger ? "ask-danger" : "primary"), ok);
    yes.value = "yes";
    row.append(no, yes);
    form.append(row);
    dialog.append(form);
    no.addEventListener("click", () => dialog.close());
    // Escape answers "no" here; it isn't for the dialog or panel behind
    dialog.addEventListener("keydown", (e) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      dialog.close();
    });
    dialog.addEventListener("close", () => {
      const agreed = dialog.returnValue === "yes";
      dialog.remove(); // showModal's focus has gone back to the button by now
      resolve(field ? (agreed ? field.value : null) : agreed);
    });
    document.body.append(dialog);
    dialog.showModal();
    if (field) field.select();
    else (danger ? no : yes).focus();
  });
}
