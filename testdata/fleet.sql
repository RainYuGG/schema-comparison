-- Disposable Oracle Free only. Define pw first and run from repository root.
whenever sqlerror exit failure rollback
alter session set container=FREEPDB1;
create user LOG identified by "&pw";
@deploy/oracle-grants.sql
create user CIM no authentication quota unlimited on users;
create table CIM.BASE (id number primary key);
begin
  for s in (select column_value as usr from table(sys.odcivarchar2list('F12SAR','F18SAR','F17SAR','SAR'))) loop
    execute immediate 'create user '||s.usr||' no authentication quota unlimited on users';
    execute immediate 'create table '||s.usr||'.T (id number primary key, parent number references '||s.usr||'.T(id))';
    execute immediate 'create synonym '||s.usr||'.S for '||s.usr||'.T';
    execute immediate 'grant select on '||s.usr||'.T to CIM';
  end loop;
end;
/
