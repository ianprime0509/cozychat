export type NodeType = "persona" | "user" | "assistant" | "tool" | "system";

/** A tool call requested by an assistant message. */
export interface ToolCall {
  id: string;
  name: string;
  /** The tool's input as JSON. */
  input: unknown;
}

/** A model identified by its ID, with whether earlier reasoning is sent back to it. */
export interface ChatModel {
  id: string;
  preserveReasoning: boolean;
}

export interface ChatNode {
  id: string;
  type: NodeType;
  content: string;
  thinking?: string;
  parent?: string;
  /** The model that generated an assistant message or tool result, if one was selected for it. */
  model?: ChatModel;
  /**
   * References to the images attached to a user message, or the image a tool
   * generated, in the order they were attached.
   */
  images?: string[];
  /** The tool calls an assistant message requested, in the order they were made. */
  toolCalls?: ToolCall[];
  /** The tool call a tool result carries out. */
  toolCallID?: string;
  toolName?: string;
  pending?: boolean;
  /**
   * Whether the node is out of the chat tree: it exists only while the
   * generation that produced it runs, and is never shown.
   */
  ephemeral?: boolean;
}

/** The type of an annotation. */
export type AnnotationType = "image";

/**
 * Content attached to a node, stored alongside the content tree rather than in
 * it: each annotation holds the ID of the node it is attached to, like a node
 * holds the ID of its parent.
 */
export interface Annotation {
  id: string;
  type: AnnotationType;
  /** The ID of the node the annotation is attached to. */
  nodeId: string;
  /** The reference to the image an image annotation holds. */
  content: string;
  /** Whether the annotation's content is yet to be generated. */
  pending?: boolean;
}

export interface ChatMetadata {
  title: string;
  /** The model selected for the chat, if one has been selected. */
  model?: ChatModel;
  /** The image model selected for the chat, if one has been selected. */
  imageModel?: string;
  selectedChildren: Record<string, string>;
  updated: string;
}

export interface Chat {
  id: string;
  metadata: ChatMetadata;
  nodes: ChatNode[];
  /** The annotations attached to the chat's nodes, in creation order, pending ones included. */
  annotations: Annotation[];
  /** The error that ended a generation for this chat, if one is still pending to report. */
  error?: string;
}

/**
 * The mode an image is served in: the image itself, or a preview of it small
 * enough to load alongside the chat it belongs to.
 */
export type ImageMode = "full" | "preview";

/** The prefix the API puts on the ID it reports an image under in place of its data. */
const imageRefPrefix = "ref:";

/**
 * The URL of an image belonging to a chat node or annotation: `owner` is the ID
 * of the node or annotation holding the image, and `ref` the reference the API
 * reports in place of its data, such as `ref:0`. Neither an owner nor a ref is
 * ever reused, so the image never changes under a given URL.
 */
export function imageURL(
  chatId: string,
  owner: string,
  ref: string,
  mode: ImageMode = "full",
): string {
  const id = ref.startsWith(imageRefPrefix) ? ref.slice(imageRefPrefix.length) : ref;
  return `/api/chats/${chatId}/images/${owner}/${id}?mode=${mode}`;
}

/**
 * Loads an image's data as a data URL, for sending an image the API reports as a
 * reference back to the API.
 */
export async function imageDataURL(chatId: string, owner: string, ref: string): Promise<string> {
  const res = await fetch(imageURL(chatId, owner, ref));
  if (!res.ok) throw new Error(`API ${res.status}: ${await res.text()}`);
  const blob = await res.blob();
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as string);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

/**
 * Downloads a chat as a JSON file in the exchange format, with its images as
 * data URLs, for transfer to or from another CozyChat.
 */
export async function downloadChat(chatId: string, filename: string): Promise<void> {
  const res = await fetch(`/api/chats/${chatId}/export`);
  if (!res.ok) throw new Error(`API ${res.status}: ${await res.text()}`);
  const url = URL.createObjectURL(await res.blob());
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  URL.revokeObjectURL(url);
}

export interface ChatSummary {
  id: string;
  title: string;
  updated: string;
}

export interface PersonaSummary {
  id: string;
  name?: string;
  description?: string;
}

export interface Persona extends PersonaSummary {
  definition: string;
}

/** A model available from the configured API. */
export interface ModelInfo {
  id: string;
  /** Whether the model accepts image input. */
  supportsImages: boolean;
  /** Whether the model generates images. */
  supportsImageOutput: boolean;
}

async function req(path: string, init?: RequestInit): Promise<any> {
  const res = await fetch(`/api/${path}`, init);
  if (!res.ok) {
    throw new Error(`API ${res.status}: ${await res.text()}`);
  }
  return res.status === 204 ? null : res.json();
}

function post(path: string, body: unknown): Promise<any> {
  return req(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

/** Typed client for the CozyChat JSON API, all routes under `/api/`. */
export const api = {
  listChats: (): Promise<{ chats: ChatSummary[] }> => req("chats"),
  createChat: (persona: string): Promise<Chat> => post("chats", { persona }),
  /** Starts a chat with a persona definition given directly, rather than a saved persona. */
  createChatWithDefinition: (definition: string): Promise<Chat> => post("chats", { definition }),
  getChat: (chatId: string): Promise<Chat> => req(`chats/${chatId}`),
  getChatOr404: (chatId: string): Promise<Chat | null> =>
    fetch(`/api/chats/${chatId}`).then((res) =>
      res.ok ? res.json() : res.status === 404 ? null : req(`chats/${chatId}`),
    ),
  deleteChat: (chatId: string): Promise<void> => req(`chats/${chatId}`, { method: "DELETE" }),
  /** Imports a chat from its JSON exchange format, keeping its ID. */
  importChat: (data: string): Promise<Chat> =>
    req("chats/import", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: data,
    }),
  setChatTitle: (chatId: string, title: string): Promise<Chat> =>
    post(`chats/${chatId}/title`, { title }),
  /** Asks the LLM for a title for a chat; resolves with the pending response whose reply becomes it. */
  generateChatTitle: (chatId: string): Promise<ChatNode> =>
    post(`chats/${chatId}/title/generate`, {}),
  /** Asks the LLM to illustrate a chat; resolves with the pending response whose tool call generates the illustration. */
  illustrate: (chatId: string, guidance: string): Promise<ChatNode> =>
    post(`chats/${chatId}/illustrate`, { guidance }),
  /** Asks the LLM to illustrate a chat up to the given message; resolves with the pending response whose tool call generates the illustration. */
  illustrateNode: (chatId: string, nodeId: string, guidance: string): Promise<ChatNode> =>
    post(`chats/${chatId}/nodes/${nodeId}/illustrate`, { guidance }),
  /** Records the model selected for a chat. */
  setChatModel: (chatId: string, model: ChatModel): Promise<Chat> =>
    post(`chats/${chatId}/model`, { model }),
  /** Records whether a chat preserves reasoning. */
  setChatPreserveReasoning: (chatId: string, preserveReasoning: boolean): Promise<Chat> =>
    post(`chats/${chatId}/preserve-reasoning`, { preserveReasoning }),
  /** Records the image model selected for a chat. */
  setChatImageModel: (chatId: string, model: string): Promise<Chat> =>
    post(`chats/${chatId}/image-model`, { model }),
  respond: (
    chatId: string,
    messageId: string,
    content: string,
    images: string[],
    model: ChatModel,
  ): Promise<{ message: ChatNode; responseId: string }> =>
    post(`chats/${chatId}/messages/${messageId}/responses`, { content, images, model }),
  stopMessage: (chatId: string, messageId: string): Promise<ChatNode> =>
    post(`chats/${chatId}/messages/${messageId}/stop`, {}),
  appendNode: (
    chatId: string,
    parent: string,
    type: NodeType,
    content: string,
    model: ChatModel,
  ): Promise<ChatNode> => post(`chats/${chatId}/nodes`, { parent, type, content, model }),
  deleteNode: (chatId: string, nodeId: string): Promise<Chat> =>
    fetch(`/api/chats/${chatId}/nodes/${nodeId}`, { method: "DELETE" }).then(async (res) => {
      if (!res.ok) throw new Error(`API ${res.status}: ${await res.text()}`);
      return res.json();
    }),
  /** Removes an annotation, such as a message's illustration, from a chat. */
  deleteAnnotation: (chatId: string, annotationId: string): Promise<Chat> =>
    req(`chats/${chatId}/annotations/${annotationId}`, { method: "DELETE" }),
  regenerate: (chatId: string, messageId: string, model: ChatModel): Promise<ChatNode> =>
    post(`chats/${chatId}/nodes/${messageId}/regenerate`, { model }),
  selectChild: (chatId: string, parentId: string, childId: string): Promise<Chat> =>
    post(`chats/${chatId}/nodes/${parentId}/select-child`, { child: childId }),
  listPersonas: (): Promise<{ personas: PersonaSummary[] }> => req("personas"),
  getPersona: (personaId: string): Promise<Persona> => req(`personas/${personaId}`),
  listModels: (): Promise<{ models: ModelInfo[] }> => req("models"),
};
