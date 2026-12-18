import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';

// GitHub-flavoured markdown renderer kept in its own module so callers can
// load it with React.lazy; react-markdown and remark-gfm are too large to ship
// in the startup chunk for text that is only shown on demand.
export default function MarkdownContent({ children }: { readonly children: string }) {
  return <ReactMarkdown remarkPlugins={[remarkGfm]}>{children}</ReactMarkdown>;
}
