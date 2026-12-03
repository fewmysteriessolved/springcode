package session

import "slices"

// Todo is one entry of the session's todo list.
type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// todoRec is a todo list written in a step. Only the last one that is not
// undone counts, so undoing a step brings back the list before it.
type todoRec struct {
	Step  int    `json:"step,omitempty"`
	Items []Todo `json:"items,omitempty"`
}

// SetTodos writes the todo list, which replaces the earlier one, as an event
// of the current step.
func (x *Session) SetTodos(items []Todo) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	rec := todoRec{Step: x.st.cur(), Items: slices.Clone(items)}
	if err := x.appendLocked(line{Todo: &rec}); err != nil {
		return err
	}
	x.st.todos = append(x.st.todos, rec)
	return nil
}

// Todos is the current todo list: the last one written in a step that is
// not undone. It is empty when there is none.
func (x *Session) Todos() []Todo {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := len(x.st.todos) - 1; i >= 0; i-- {
		if r := x.st.todos[i]; !x.st.hidden(r.Step) {
			return slices.Clone(r.Items)
		}
	}
	return nil
}
