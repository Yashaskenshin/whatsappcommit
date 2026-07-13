package main
import ("database/sql"; "fmt"; "os"; "path/filepath"; _ "modernc.org/sqlite")
func main() {
  home,_:=os.UserHomeDir(); db,_:=sql.Open("sqlite",filepath.Join(home,".commit","commit.db")); defer db.Close()
  db.Exec(`UPDATE commitments SET person_name='Prasanna Cf', chat_name='Prasanna Cf' WHERE chat_jid='15208630210649@lid' AND length('Prasanna Cf') > length(person_name)`)
  db.Exec(`UPDATE messages SET sender_name='Prasanna Cf', chat_name='Prasanna Cf' WHERE chat_jid='15208630210649@lid' AND is_from_me=0`)
  db.Exec(`UPDATE commitments SET person_name=chat_name WHERE lower(trim(person_name)) IN ('sir','unknown') AND chat_name!=''`)
  rows,_:=db.Query(`SELECT person_name, title FROM commitments WHERE chat_jid='15208630210649@lid' OR title='Drop off' LIMIT 6`)
  for rows.Next() { var pn,t string; rows.Scan(&pn,&t); fmt.Printf("%s -> %q\n",t,pn) }
}
