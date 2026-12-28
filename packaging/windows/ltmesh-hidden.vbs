Set shell = CreateObject("WScript.Shell")
script = WScript.ScriptFullName
base = Left(script, InStrRev(script, "\"))
command = """" & base & "ltmeshd.exe"""
For i = 0 To WScript.Arguments.Count - 1
  command = command & " """ & Replace(WScript.Arguments(i), """", """""") & """"
Next
shell.Run command, 0, True
