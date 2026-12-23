// getComputedStyle of ::before and ::after gives used sizes, margins and
// insets, as for elements.
[...document.querySelectorAll('.t')].flatMap((e) => ['::before', '::after'].map((p) => {
  const cs = getComputedStyle(e, p);
  return e.localName + ' ' + e.className + p + ': ' + ['display', 'width', 'height', 'marginTop', 'marginLeft', 'marginRight', 'paddingLeft', 'top', 'left', 'right', 'bottom', 'transform', 'transformOrigin', 'perspectiveOrigin', 'minWidth', 'inlineSize', 'lineHeight', 'content'].map((k) => cs[k]).join(' | ');
})).join('\n')
