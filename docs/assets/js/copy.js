// copy adds a button to a block of code that puts it on the clipboard.
export function copy(block, say) {
  const code = block.querySelector('code');
  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = 'Copy';
  let timer;
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(code.textContent.trimEnd());
      button.textContent = 'Copied';
      say('Copied');
    } catch {
      getSelection().selectAllChildren(code);
      button.textContent = 'Selected';
      say('The browser did not allow copying. The code is selected instead.');
    }
    clearTimeout(timer);
    timer = setTimeout(() => { button.textContent = 'Copy'; }, 2000);
  });
  block.append(button);
}
