// copy adds a button to a command that puts it on the clipboard.
export function copy(box, say) {
  const code = box.querySelector('code');
  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = 'Copy';
  let timer;
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(code.textContent);
      button.textContent = 'Copied';
      say('Copied');
    } catch {
      getSelection().selectAllChildren(code);
      button.textContent = 'Selected';
      say('The browser did not allow copying. The command is selected instead.');
    }
    clearTimeout(timer);
    timer = setTimeout(() => { button.textContent = 'Copy'; }, 2000);
  });
  box.append(button);
}
